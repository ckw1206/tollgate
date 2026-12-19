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
	// An unwanted sign-up with no history is removed and audited.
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

	// A user with an API key keeps their history: 409, and they're still there.
	if _, _, err := e.store.CreateKey(ctx, e.member.ID, repo.KeyInput{Alias: "k", GroupID: e.group.ID, BudgetType: "unlimited"}); err != nil {
		t.Fatal(err)
	}
	if w := e.as("admin@x.io", "DELETE", "/console/api/v1/users/"+e.member.ID, nil); w.Code != 409 || errCode(t, w) != "user_has_history" {
		t.Fatalf("delete with key: %d %s", w.Code, w.Body)
	}
	if u, err := e.store.GetUser(ctx, e.member.ID); err != nil || u.Disabled {
		t.Fatalf("refused delete must leave the user as is: %v %+v", err, u)
	}

	// A deleted user's open session stops working.
	victim, _ := e.store.CreateUser(ctx, "gone@x.io", "G", "hunter22hunter22", "member", e.group.ID)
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

// Disable and enable from the list are PUT disabled:true/false; a disabled user's
// session stops working and re-enabling restores access.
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
	if w := e.as("admin@x.io", "PUT", "/console/api/v1/users/"+e.member.ID, map[string]any{"disabled": false}); w.Code != 200 {
		t.Fatalf("enable: %d %s", w.Code, w.Body)
	}
	if w := e.as("member@x.io", "GET", "/auth/me", nil); w.Code != 200 {
		t.Fatalf("me after enable: %d", w.Code)
	}
	if w := e.as("viewer@x.io", "PUT", "/console/api/v1/users/"+e.member.ID, map[string]any{"disabled": true}); w.Code != 403 {
		t.Fatalf("viewer disable: %d", w.Code)
	}
}
