package consoleapi

import (
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"tollgate/console/auth"
	"tollgate/console/rbac"
	"tollgate/core/api"
	"tollgate/core/db/repo"
)

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	us, err := s.Store.ListUsers(r.Context())
	if err != nil {
		storeErr(w, err)
		return
	}
	api.WriteJSON(w, 200, us)
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email    string `json:"email"`
		Name     string `json:"name"`
		Role     string `json:"role"`
		GroupID  string `json:"group_id"`
		Password string `json:"password"`
	}
	if !decode(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Email) == "" {
		badRequest(w, "email is required")
		return
	}
	if !rbac.ValidRole(in.Role) {
		badRequest(w, "role must be admin, member, or viewer")
		return
	}
	if len(in.Password) < 12 {
		badRequest(w, "password must be at least 12 characters")
		return
	}
	if _, err := s.Store.GetGroup(r.Context(), in.GroupID); err != nil {
		badRequest(w, "unknown group")
		return
	}
	u, err := s.Store.CreateUser(r.Context(), in.Email, in.Name, in.Password, in.Role, in.GroupID)
	if err != nil {
		if errors.Is(err, repo.ErrConflict) {
			api.WriteError(w, 409, "invalid_request_error", "email_taken", "a user with this email already exists")
			return
		}
		storeErr(w, err)
		return
	}
	s.audit(r, "user.create", "users", u.ID, nil, u)
	api.WriteJSON(w, 201, u)
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var in repo.UserUpdate
	if !decode(w, r, &in) {
		return
	}
	if in.Role != nil && !rbac.ValidRole(*in.Role) {
		badRequest(w, "role must be admin, member, or viewer")
		return
	}
	if in.Password != nil && *in.Password != "" && len(*in.Password) < 12 {
		badRequest(w, "password must be at least 12 characters")
		return
	}
	// Pending is one-way: an admin approves (false). Setting it would lock an account
	// out of the console while its API keys keep working at the gateway; disable instead.
	if in.Pending != nil && *in.Pending {
		badRequest(w, "pending can only be cleared; disable the account instead")
		return
	}
	// Unlinking is the only change allowed here: a link is made by the user proving the
	// password during Google sign-in, never by an admin.
	if in.GoogleLinked != nil && *in.GoogleLinked {
		badRequest(w, "google_linked can only be cleared; users link by signing in with Google")
		return
	}
	if in.GroupID != nil {
		if _, err := s.Store.GetGroup(r.Context(), *in.GroupID); err != nil {
			badRequest(w, "unknown group")
			return
		}
	}
	before, err := s.Store.GetUser(r.Context(), id)
	if err != nil {
		storeErr(w, err)
		return
	}
	// A Google-only account has no password: unlinking it would lock the user out, since
	// the next Google sign-in asks for a password they don't have. Set one in the same
	// request, or disable the account.
	newPassword := in.Password != nil && *in.Password != ""
	if in.GoogleLinked != nil && !*in.GoogleLinked && before.GoogleLinked && !before.HasPassword && !newPassword {
		badRequest(w, "this account has no password; set one before unlinking Google, or disable it")
		return
	}
	if !s.knownModels(w, r, in.ExtraModels, before.ExtraModels) {
		return
	}
	// Compare canonical IDs: Postgres also accepts the path id uppercase or without dashes.
	self := before.ID == auth.UserFrom(r.Context()).ID
	if self && ((in.Role != nil && *in.Role != "admin") || (in.Disabled != nil && *in.Disabled)) {
		badRequest(w, "you can't demote or disable yourself")
		return
	}
	if self && ((in.GroupID != nil && *in.GroupID != before.GroupID) || (in.ExtraModels != nil && !slices.Equal(*in.ExtraModels, before.ExtraModels))) {
		badRequest(w, "you can't change your own group or model access")
		return
	}
	after, err := s.Store.UpdateUser(r.Context(), id, in)
	if err != nil {
		storeErr(w, err)
		return
	}
	s.audit(r, "user.update", "users", id, before, after)
	// Disabling, setting a password or unlinking Google ends the user's console
	// sessions, so re-enabling later doesn't revive a stolen cookie. Revoking is
	// idempotent and keyed on the request, not the change: a retried disable or
	// unlink (the first committed, then the revoke failed) revokes again.
	if (in.Disabled != nil && *in.Disabled) || newPassword || (in.GoogleLinked != nil && !*in.GoogleLinked) {
		if err := s.Sessions.RevokeUser(r, after.ID); err != nil {
			slog.Error("revoke sessions", "user", after.ID, "err", err)
			api.WriteError(w, 500, "api_error", "internal", "user updated, but their sessions could not be ended; retry")
			return
		}
	}
	n, err := s.Store.CountKeysOutsideAccess(r.Context(), "", after.ID)
	if err != nil {
		storeErr(w, err)
		return
	}
	api.WriteJSON(w, 200, struct {
		*repo.User
		AffectedKeys int `json:"affected_keys"` // see updateGroup
	}{after, n})
}

// deleteUser is the DELETE route. Only a pending account (a Google sign-up nobody
// approved, which never had access) is removed; anyone else gets 409 and is disabled
// instead (PUT disabled:true), so their spend, including playground spend not yet
// flushed, stays attributable.
func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request) {
	u, err := s.Store.GetUser(r.Context(), r.PathValue("id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	if u.ID == auth.UserFrom(r.Context()).ID { // canonical, like updateUser
		badRequest(w, "you can't delete yourself")
		return
	}
	if err := s.Store.DeletePendingUser(r.Context(), u.ID); err != nil {
		if errors.Is(err, repo.ErrNotPending) || errors.Is(err, repo.ErrUserHasHistory) {
			api.WriteError(w, 409, "invalid_request_error", "not_deletable",
				"only pending sign-ups can be deleted; disable this account instead")
			return
		}
		storeErr(w, err)
		return
	}
	s.audit(r, "user.delete", "users", u.ID, u, nil)
	w.WriteHeader(204)
}
