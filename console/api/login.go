package consoleapi

import (
	"log/slog"
	"net/http"

	"golang.org/x/crypto/bcrypt"

	"tollgate/console/auth"
	"tollgate/console/rbac"
	"tollgate/core/api"
	"tollgate/core/db/repo"
)

// dummyHash makes unknown-email logins as slow as wrong-password ones, so
// response time doesn't reveal which emails have accounts.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("tollgate-dummy-password"), repo.PasswordCost)

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var in struct{ Email, Password string }
	if !decode(w, r, &in) {
		return
	}
	in.Email = repo.NormalizeEmail(in.Email) // one form for the throttle and the lookup
	ip := auth.ClientIP(r, s.TrustedProxies)
	// Reserve the attempt before the password check: a concurrent burst can't
	// get more than LoginMaxFailures guesses past a check that runs first.
	if ok, err := s.Cache.LoginAttempt(r.Context(), ip, in.Email); err != nil || !ok {
		if err != nil {
			slog.Error("login throttle", "err", err)
		}
		api.WriteError(w, 429, "rate_limit_error", "too_many_attempts", "too many failed attempts; try again in 15 minutes")
		return
	}
	u, err := s.Store.GetUserByEmail(r.Context(), in.Email)
	if err != nil {
		bcrypt.CompareHashAndPassword(dummyHash, []byte(in.Password))
	}
	if err != nil || u.Disabled || !repo.CheckPassword(u, in.Password) {
		api.WriteError(w, 401, "authentication_error", "invalid_credentials", "invalid email or password") // the reservation stands as the failure
		return
	}
	if err := s.Cache.LoginSucceeded(r.Context(), ip, in.Email); err != nil {
		slog.Error("login throttle reset", "err", err)
	}
	if err := s.Sessions.Start(r.Context(), w, u.ID); err != nil {
		storeErr(w, err)
		return
	}
	s.writeMe(w, r, u)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	s.Sessions.End(w, r)
	w.WriteHeader(204)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	s.writeMe(w, r, auth.UserFrom(r.Context()))
}

// meServer is the server blob /auth/me returns to EVERY authenticated role, so
// it must never contain secrets: budget_webhook_url (its URL path may be the
// credential, or it may embed user:pass@host) is deliberately omitted. Admins
// read the full settings — including the webhook URL — from
// GET /console/api/v1/settings (settings:read, admin-only).
type meServer struct {
	*repo.Settings
	Version            string `json:"version"`
	Commit             string `json:"commit"`
	SpendRetentionDays int    `json:"spend_retention_days"` // per-request logs; totals outlive it (#26)
}

func (s *Server) writeMe(w http.ResponseWriter, r *http.Request, u *repo.User) {
	st, err := s.Store.GetSettings(r.Context())
	if err != nil {
		storeErr(w, err)
		return
	}
	redacted := *st
	redacted.BudgetWebhookURL = ""
	server := meServer{Settings: &redacted, Version: s.Version, Commit: s.Commit, SpendRetentionDays: s.SpendRetentionDays}
	api.WriteJSON(w, 200, map[string]any{"user": u, "permissions": rbac.Permissions(u.Role), "server": server})
}
