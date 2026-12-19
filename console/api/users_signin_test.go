package consoleapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"tollgate/core/db/repo"
)

// TestUsers_SignInMethodAndUnlink covers the Users page's sign-in info and the admin
// "Unlink Google" action (PUT google_linked:false).
func TestUsers_SignInMethodAndUnlink(t *testing.T) {
	e := newTenv(t)
	ctx := context.Background()
	member, err := e.store.GetUserByEmail(ctx, "member@x.io")
	if err != nil {
		t.Fatal(err)
	}
	if err := e.store.MarkGoogleLinked(ctx, member.ID); err != nil {
		t.Fatal(err)
	}
	gOnly, err := e.store.CreatePendingUser(ctx, "gonly@x.io", "G")
	if err != nil {
		t.Fatal(err)
	}

	// The list carries what the Sign-in column needs.
	users := decodeInto[[]map[string]any](t, e.as("admin@x.io", "GET", "/console/api/v1/users", nil))
	byEmail := map[string]map[string]any{}
	for _, u := range users {
		byEmail[u["email"].(string)] = u
		if _, leaked := u["password_hash"]; leaked {
			t.Fatal("password_hash must never be returned")
		}
	}
	for email, want := range map[string][2]bool{"admin@x.io": {true, false}, "member@x.io": {true, true}, "gonly@x.io": {false, true}} {
		if u := byEmail[email]; u["has_password"] != want[0] || u["google_linked"] != want[1] {
			t.Errorf("%s: has_password=%v google_linked=%v, want %v", email, u["has_password"], u["google_linked"], want)
		}
	}

	put := func(as, id string, body map[string]any) (int, string) {
		w := e.as(as, "PUT", "/console/api/v1/users/"+id, body)
		return w.Code, w.Body.String()
	}
	// Denied role (CLAUDE.md): a member can't unlink anyone.
	if code, body := put("member@x.io", member.ID, map[string]any{"google_linked": false}); code != 403 {
		t.Fatalf("member unlink: %d %s", code, body)
	}
	// Linking is never an admin action.
	if code, body := put("admin@x.io", gOnly.ID, map[string]any{"google_linked": true}); code != 400 {
		t.Fatalf("admin link: %d %s", code, body)
	}
	// A Google-only account can't be unlinked without a password: it would be locked out.
	if code, body := put("admin@x.io", gOnly.ID, map[string]any{"google_linked": false}); code != 400 || !strings.Contains(body, "no password") {
		t.Fatalf("unlink google-only: %d %s", code, body)
	}
	if u, _ := e.store.GetUser(ctx, gOnly.ID); !u.GoogleLinked {
		t.Fatal("refused unlink must not change the account")
	}
	// ...but it can be, together with a new password.
	if code, body := put("admin@x.io", gOnly.ID, map[string]any{"google_linked": false, "password": "a-new-password-123"}); code != 200 ||
		!strings.Contains(body, `"google_linked":false`) || !strings.Contains(body, `"has_password":true`) {
		t.Fatalf("unlink with password: %d %s", code, body)
	}
	// An account with a password unlinks; its next Google sign-in asks for the password again.
	if code, body := put("admin@x.io", member.ID, map[string]any{"google_linked": false}); code != 200 || !strings.Contains(body, `"google_linked":false`) {
		t.Fatalf("unlink: %d %s", code, body)
	}
	if u, _ := e.store.GetUser(ctx, member.ID); u.GoogleLinked {
		t.Fatal("unlink not stored")
	}
	// The audit log records the change.
	entries, _, _ := e.store.ListAudit(ctx, repo.AuditFilter{Action: "user.update", Limit: 50})
	var audited bool
	for _, en := range entries {
		var d struct {
			Before, After struct {
				GoogleLinked bool `json:"google_linked"`
			}
		}
		if en.ResourceID == member.ID && json.Unmarshal(en.Details, &d) == nil && d.Before.GoogleLinked && !d.After.GoogleLinked {
			audited = true
		}
	}
	if !audited {
		t.Fatalf("no user.update audit entry records the unlink: %d entries", len(entries))
	}
}
