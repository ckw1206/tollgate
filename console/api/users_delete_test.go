package consoleapi

import (
	"context"
	"testing"

	"tollgate/core/db/repo"
)

func TestUsers_Delete(t *testing.T) {
	e := newTenv(t)
	ctx := context.Background()
	signup, err := e.store.CreatePendingUser(ctx, "signup@x.io", "S")
	if err != nil {
		t.Fatal(err)
	}
	// Denied role (CLAUDE.md): a member can't delete anyone.
	if w := e.as("member@x.io", "DELETE", "/console/api/v1/users/"+signup.ID, nil); w.Code != 403 {
		t.Fatalf("member delete: %d %s", w.Code, w.Body)
	}
	// An unapproved sign-up is removed and audited.
	if w := e.as("admin@x.io", "DELETE", "/console/api/v1/users/"+signup.ID, nil); w.Code != 204 {
		t.Fatalf("delete signup: %d %s", w.Code, w.Body)
	}
	if _, err := e.store.GetUser(ctx, signup.ID); err != repo.ErrNotFound {
		t.Fatalf("signup still there: %v", err)
	}
	entries, _, _ := e.store.ListAudit(ctx, repo.AuditFilter{Action: "user.delete", Limit: 10})
	if len(entries) != 1 || entries[0].ResourceID != signup.ID {
		t.Fatalf("audit: %+v", entries)
	}
	if w := e.as("admin@x.io", "DELETE", "/console/api/v1/users/"+signup.ID, nil); w.Code != 404 {
		t.Fatalf("delete again: %d", w.Code)
	}

	// Anyone who isn't pending may have spend the database hasn't seen yet (a
	// playground stream, the in-process buffer): 409, disable instead. This holds even
	// with no keys, invites or spend rows at all, and once a sign-up is approved.
	approved, _ := e.store.CreatePendingUser(ctx, "approved@x.io", "A")
	no := false
	if _, err := e.store.UpdateUser(ctx, approved.ID, repo.UserUpdate{Pending: &no}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{e.member.ID, e.viewer.ID, approved.ID} {
		if w := e.as("admin@x.io", "DELETE", "/console/api/v1/users/"+id, nil); w.Code != 409 || errCode(t, w) != "not_deletable" {
			t.Fatalf("delete %s: %d %s", id, w.Code, w.Body)
		}
		if u, err := e.store.GetUser(ctx, id); err != nil || u.Disabled {
			t.Fatalf("refused delete must leave the user as is: %v %+v", err, u)
		}
	}

	// A deleted sign-up's open session (it can reach /auth/me while pending) stops working.
	victim, _ := e.store.CreateUser(ctx, "gone@x.io", "G", "hunter22hunter22", "member", e.group.ID)
	yes := true
	if _, err := e.store.UpdateUser(ctx, victim.ID, repo.UserUpdate{Pending: &yes}); err != nil {
		t.Fatal(err)
	}
	if w := e.as("gone@x.io", "GET", "/auth/me", nil); w.Code != 200 {
		t.Fatalf("me before: %d", w.Code)
	}
	if w := e.as("admin@x.io", "DELETE", "/console/api/v1/users/"+victim.ID, nil); w.Code != 204 {
		t.Fatalf("delete victim: %d %s", w.Code, w.Body)
	}
	if w := e.as("gone@x.io", "GET", "/auth/me", nil); w.Code != 401 {
		t.Fatalf("me after delete: %d", w.Code)
	}
}

// Disable and enable from the list are PUT disabled:true/false. Disabling ends
// the user's sessions: re-enabling restores the account, not an old cookie
// (which may be the stolen one the admin was reacting to).
func TestUsers_DisableEnable(t *testing.T) {
	e := newTenv(t)
	if w := e.as("member@x.io", "GET", "/auth/me", nil); w.Code != 200 {
		t.Fatalf("me: %d", w.Code)
	}
	if w := e.as("admin@x.io", "PUT", "/console/api/v1/users/"+e.member.ID, map[string]any{"disabled": true}); w.Code != 200 {
		t.Fatalf("disable: %d %s", w.Code, w.Body)
	}
	if w := e.as("member@x.io", "GET", "/auth/me", nil); w.Code != 401 {
		t.Fatalf("me while disabled: %d", w.Code)
	}
	if w := e.raw("", "POST", "/auth/login", map[string]string{"email": "member@x.io", "password": "hunter22hunter22"}); w.Code != 401 || len(w.Result().Cookies()) != 0 {
		t.Fatalf("sign-in while disabled: %d %s", w.Code, w.Body)
	}
	if w := e.as("admin@x.io", "PUT", "/console/api/v1/users/"+e.member.ID, map[string]any{"disabled": false}); w.Code != 200 {
		t.Fatalf("enable: %d %s", w.Code, w.Body)
	}
	if w := e.as("member@x.io", "GET", "/auth/me", nil); w.Code != 401 {
		t.Fatalf("old session after enable: %d, want 401", w.Code)
	}
	delete(e.cookies, "member@x.io") // sign in again
	if w := e.as("member@x.io", "GET", "/auth/me", nil); w.Code != 200 {
		t.Fatalf("me after a fresh sign-in: %d", w.Code)
	}
	// Only disabling ends sessions: saving the row with disabled:false doesn't.
	if w := e.as("admin@x.io", "PUT", "/console/api/v1/users/"+e.member.ID, map[string]any{"disabled": false}); w.Code != 200 {
		t.Fatalf("no-op enable: %d %s", w.Code, w.Body)
	}
	if w := e.as("member@x.io", "GET", "/auth/me", nil); w.Code != 200 {
		t.Fatalf("a no-op enable signed the user out: %d", w.Code)
	}
	if w := e.as("viewer@x.io", "PUT", "/console/api/v1/users/"+e.member.ID, map[string]any{"disabled": true}); w.Code != 403 {
		t.Fatalf("viewer disable: %d", w.Code)
	}
}
