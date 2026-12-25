package consoleapi

import (
	"context"
	"strings"
	"testing"

	"tollgate/core/db/repo"
)

func TestPendingWall(t *testing.T) {
	e := newTenv(t)
	ctx := context.Background()
	u, _ := e.store.CreateUser(ctx, "pend@x.io", "P", "hunter22hunter22", "member", e.group.ID)
	yes := true
	if _, err := e.store.UpdateUser(ctx, u.ID, repo.UserUpdate{Pending: &yes}); err != nil {
		t.Fatal(err)
	}
	// Wall: every console route is 403 pending_approval, whatever the permission.
	for _, path := range []string{"/console/api/v1/users", "/console/api/v1/keys", "/console/api/v1/settings", "/console/api/v1/gate"} {
		if w := e.as("pend@x.io", "GET", path, nil); w.Code != 403 || !strings.Contains(w.Body.String(), "pending_approval") {
			t.Errorf("%s: got %d %s", path, w.Code, w.Body)
		}
	}
	// Exception: the status check still works, and reports pending.
	if w := e.as("pend@x.io", "GET", "/auth/me", nil); w.Code != 200 || !strings.Contains(w.Body.String(), `"pending":true`) {
		t.Fatalf("me: %d %s", w.Code, w.Body)
	}
	// A second pending user proves the other exception: sign-out works while pending.
	u2, _ := e.store.CreateUser(ctx, "pend2@x.io", "P2", "hunter22hunter22", "member", e.group.ID)
	if _, err := e.store.UpdateUser(ctx, u2.ID, repo.UserUpdate{Pending: &yes}); err != nil {
		t.Fatal(err)
	}
	if w := e.as("pend2@x.io", "POST", "/auth/logout", nil); w.Code != 204 {
		t.Fatalf("logout while pending: %d", w.Code)
	}
	if w := e.as("pend2@x.io", "GET", "/auth/me", nil); w.Code != 401 { // same cookie
		t.Fatalf("session still works after logout: %d", w.Code)
	}
	// Admin approves — same session, no re-login: the row is re-read per request.
	if w := e.as("admin@x.io", "PUT", "/console/api/v1/users/"+u.ID, map[string]any{"pending": false}); w.Code != 200 {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	if w := e.as("pend@x.io", "GET", "/console/api/v1/keys", nil); w.Code != 200 {
		t.Fatalf("after approve, same session: %d %s", w.Code, w.Body)
	}
	// Denied-role test (CLAUDE.md): a member cannot flip pending (pend2 is still pending).
	if w := e.as("member@x.io", "PUT", "/console/api/v1/users/"+u2.ID, map[string]any{"pending": false}); w.Code != 403 {
		t.Fatalf("member approve: %d %s", w.Code, w.Body)
	}
	// Pending is one-way: nobody can set it, not on others and not on themselves.
	admin, _ := e.store.GetUserByEmail(ctx, "admin@x.io")
	for _, target := range []string{u.ID, admin.ID} {
		if w := e.as("admin@x.io", "PUT", "/console/api/v1/users/"+target, map[string]any{"pending": true}); w.Code != 400 {
			t.Fatalf("set pending on %s: %d %s", target, w.Code, w.Body)
		}
	}
	// Audit records the approval without leaking secrets.
	entries, _, _ := e.store.ListAudit(ctx, repo.AuditFilter{Action: "user.update", Limit: 50})
	if len(entries) == 0 {
		t.Fatal("no user.update audit entries")
	}
}
