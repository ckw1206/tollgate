package consoleapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"tollgate/core/db/repo"
)

// Endpoints are variables so tests can point them at a stub server.
var (
	googleAuthURL     = "https://accounts.google.com/o/oauth2/v2/auth"
	googleTokenURL    = "https://oauth2.googleapis.com/token"
	googleUserinfoURL = "https://openidconnect.googleapis.com/v1/userinfo"
)

type googleUserInfo struct {
	Email         string `json:"email"`
	EmailVerified bool   `json:"email_verified"`
	Name          string `json:"name"`
}

func (s *Server) googleEnabled() bool { return s.GoogleClientID != "" && s.GoogleClientSecret != "" }

// googleStart redirects to Google's consent screen with a one-shot state nonce.
func (s *Server) googleStart(w http.ResponseWriter, r *http.Request) {
	if !s.googleEnabled() {
		notFound(w)
		return
	}
	state := repo.RandomToken(32)
	if err := s.Cache.SetGoogleState(r.Context(), state, 10*time.Minute); err != nil {
		storeErr(w, err)
		return
	}
	http.Redirect(w, r, googleAuthURL+"?"+url.Values{
		"client_id":     {s.GoogleClientID},
		"redirect_uri":  {s.BaseURL + "/auth/google/callback"},
		"response_type": {"code"},
		"scope":         {"openid email profile"},
		"state":         {state},
	}.Encode(), http.StatusFound)
}

// googleCallback exchanges the code, verifies the account, and starts a session.
// A new email gets a pending account: an admin must approve it before anything works.
// Never log the code, tokens, or state values.
func (s *Server) googleCallback(w http.ResponseWriter, r *http.Request) {
	fail := func() { http.Redirect(w, r, "/login?error=google", http.StatusFound) }
	if !s.googleEnabled() {
		notFound(w)
		return
	}
	q := r.URL.Query()
	if q.Get("error") != "" { // user denied consent
		fail()
		return
	}
	state := q.Get("state")
	if state == "" || !s.Cache.ConsumeGoogleState(r.Context(), state) {
		fail()
		return
	}
	cfg := &oauth2.Config{
		ClientID:     s.GoogleClientID,
		ClientSecret: s.GoogleClientSecret,
		RedirectURL:  s.BaseURL + "/auth/google/callback",
		Endpoint:     oauth2.Endpoint{AuthURL: googleAuthURL, TokenURL: googleTokenURL},
	}
	tok, err := cfg.Exchange(r.Context(), q.Get("code"))
	if err != nil {
		slog.Error("google token exchange", "err", err)
		fail()
		return
	}
	ui, err := fetchGoogleUserinfo(r, tok.AccessToken)
	if err != nil {
		slog.Error("google userinfo", "err", err)
		fail()
		return
	}
	if !ui.EmailVerified || ui.Email == "" {
		fail()
		return
	}
	email := strings.ToLower(strings.TrimSpace(ui.Email))
	u, err := s.Store.GetUserByEmail(r.Context(), email)
	switch {
	case err == nil && u.Disabled:
		fail() // disabled accounts stay out, same as password login
	case err == nil: // existing account: sign in as-is
	case errors.Is(err, repo.ErrNotFound):
		if u, err = s.Store.CreatePendingUser(r.Context(), email, ui.Name); err != nil {
			slog.Error("google create pending user", "err", err)
			fail()
			return
		}
	default:
		slog.Error("google user lookup", "err", err)
		fail()
		return
	}
	if err := s.Sessions.Start(r.Context(), w, u.ID); err != nil {
		storeErr(w, err)
		return
	}
	http.Redirect(w, r, "/", http.StatusFound)
}

func fetchGoogleUserinfo(r *http.Request, accessToken string) (*googleUserInfo, error) {
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, googleUserinfoURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, errors.New("google userinfo: unexpected status")
	}
	var ui googleUserInfo
	if err := json.NewDecoder(res.Body).Decode(&ui); err != nil {
		return nil, err
	}
	return &ui, nil
}
