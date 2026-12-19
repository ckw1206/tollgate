package consoleapi

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"tollgate/console/auth"
	"tollgate/core/api"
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

// googleBeforeSetup reports whether first-run setup hasn't happened yet (no users at
// all). Google sign-in is refused until then: a pending user created by an anonymous
// sign-in would make setup's "no users yet" guard fail forever. A store error counts
// as not set up, so the check fails closed.
func (s *Server) googleBeforeSetup(r *http.Request) bool {
	n, err := s.Store.CountUsers(r.Context())
	if err != nil {
		slog.Error("google: count users", "err", err)
		return true
	}
	return n == 0
}

// googleStateCookie binds the OAuth state to the browser that started the flow. The
// Redis nonce alone proves only that *someone* started it, so an attacker could send a
// victim their own callback URL and sign the victim into the attacker's account (login
// CSRF). Lax lets the cookie ride Google's top-level redirect back to us.
const googleStateCookie = "tollgate_oauth_state"

// googleStart redirects to Google's consent screen with a one-shot state nonce.
func (s *Server) googleStart(w http.ResponseWriter, r *http.Request) {
	if !s.googleEnabled() {
		notFound(w)
		return
	}
	if s.googleBeforeSetup(r) {
		http.Redirect(w, r, "/login?error=google", http.StatusFound)
		return
	}
	state := repo.RandomToken(32)
	// PKCE: the verifier stays in Redis with the state, so a stolen code can't be
	// redeemed without it.
	verifier := oauth2.GenerateVerifier()
	if err := s.Cache.SetGoogleState(r.Context(), state, verifier, 10*time.Minute); err != nil {
		storeErr(w, err)
		return
	}
	http.SetCookie(w, &http.Cookie{Name: googleStateCookie, Value: state, Path: "/auth/google/callback",
		HttpOnly: true, Secure: !s.Sessions.Insecure, SameSite: http.SameSiteLaxMode, MaxAge: 600})
	http.Redirect(w, r, googleAuthURL+"?"+url.Values{
		"client_id":             {s.GoogleClientID},
		"redirect_uri":          {s.BaseURL + "/auth/google/callback"},
		"response_type":         {"code"},
		"scope":                 {"openid email profile"},
		"state":                 {state},
		"code_challenge":        {oauth2.S256ChallengeFromVerifier(verifier)},
		"code_challenge_method": {"S256"},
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
	c, cerr := r.Cookie(googleStateCookie)
	if state == "" || cerr != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(state)) != 1 {
		fail()
		return
	}
	// This browser's flow is ending either way: drop the cookie.
	http.SetCookie(w, &http.Cookie{Name: googleStateCookie, Value: "", Path: "/auth/google/callback",
		HttpOnly: true, Secure: !s.Sessions.Insecure, SameSite: http.SameSiteLaxMode, MaxAge: -1})
	verifier, ok := s.Cache.ConsumeGoogleState(r.Context(), state)
	if !ok || s.googleBeforeSetup(r) { // no admin yet: checked after the state, so a stray hit costs no DB query
		fail()
		return
	}
	cfg := &oauth2.Config{
		ClientID:     s.GoogleClientID,
		ClientSecret: s.GoogleClientSecret,
		RedirectURL:  s.BaseURL + "/auth/google/callback",
		Endpoint:     oauth2.Endpoint{AuthURL: googleAuthURL, TokenURL: googleTokenURL},
	}
	tok, err := cfg.Exchange(r.Context(), q.Get("code"), oauth2.VerifierOption(verifier))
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
	case err == nil && u.GoogleLinked: // linked before: remember the link, sign in directly
	case err == nil: // existing but not linked: the password must confirm the link
		token := repo.RandomToken(32)
		if err = s.Cache.SetLinkToken(r.Context(), token, u.ID, 5*time.Minute); err != nil {
			storeErr(w, err)
			return
		}
		http.Redirect(w, r, "/link?token="+url.QueryEscape(token), http.StatusFound)
		return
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

// linkConfirm completes a Google link: the browser presents the link token issued by
// the callback plus the existing account's password. The password is the proof of
// ownership; on a match the account is marked linked and a session starts.
func (s *Server) linkConfirm(w http.ResponseWriter, r *http.Request) {
	var in struct{ Token, Password string }
	if !decode(w, r, &in) {
		return
	}
	userID, ok := s.Cache.GetLinkToken(r.Context(), in.Token)
	if !ok {
		api.WriteError(w, 400, "invalid_request", "invalid_link_token", "link expired or invalid; sign in with Google again")
		return
	}
	u, err := s.Store.GetUser(r.Context(), userID)
	if err != nil {
		storeErr(w, err) // ErrNotFound -> 404; genuine DB failures -> 500 (logged); fail closed
		return
	}
	ip := auth.ClientIP(r, s.TrustedProxies)
	if u.Disabled { // a disabled account must not confirm a link, same as password login
		s.Cache.RecordLoginFailure(r.Context(), ip, u.Email)
		api.WriteError(w, 401, "authentication_error", "invalid_credentials", "invalid email or password")
		return
	}
	if blocked, err := s.Cache.LoginBlocked(r.Context(), ip, u.Email); err != nil || blocked {
		if err != nil {
			slog.Error("link throttle", "err", err)
		}
		api.WriteError(w, 429, "rate_limit_error", "too_many_attempts", "too many failed attempts; try again in 15 minutes")
		return
	}
	if !repo.CheckPassword(u, in.Password) {
		s.Cache.RecordLoginFailure(r.Context(), ip, u.Email)
		api.WriteError(w, 401, "authentication_error", "invalid_credentials", "invalid email or password")
		return
	}
	s.Cache.ClearLoginFailures(r.Context(), u.Email)
	if err := s.Cache.DelLinkToken(r.Context(), in.Token); err != nil {
		storeErr(w, err)
		return
	}
	if err := s.Store.MarkGoogleLinked(r.Context(), u.ID); err != nil {
		storeErr(w, err)
		return
	}
	if err := s.Sessions.Start(r.Context(), w, u.ID); err != nil {
		storeErr(w, err)
		return
	}
	api.WriteJSON(w, 200, u)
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
