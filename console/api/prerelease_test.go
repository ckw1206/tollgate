package consoleapi

import (
	"context"
	"strings"
	"testing"

	"tollgate/core/db/repo"
)

// Setting a user's password ends their sessions. An admin resetting their own
// password stays signed in on the browser they did it from, and only there.
func TestUsers_PasswordResetEndsSessions(t *testing.T) {
	e := newTenv(t)
	if w := e.as("member@x.io", "GET", "/auth/me", nil); w.Code != 200 {
		t.Fatalf("me: %d", w.Code)
	}
	if w := e.as("admin@x.io", "PUT", "/console/api/v1/users/"+e.member.ID, map[string]any{"password": "a-new-long-password"}); w.Code != 200 {
		t.Fatalf("reset: %d %s", w.Code, w.Body)
	}
	if w := e.as("member@x.io", "GET", "/auth/me", nil); w.Code != 401 {
		t.Fatalf("member's old session after reset: %d, want 401", w.Code)
	}

	// The admin's second browser.
	login := e.raw("", "POST", "/auth/login", map[string]string{"email": "admin@x.io", "password": "hunter22hunter22"})
	if login.Code != 200 {
		t.Fatalf("second login: %d", login.Code)
	}
	other := login.Result().Cookies()[0]
	if w := e.as("admin@x.io", "PUT", "/console/api/v1/users/"+e.admin.ID, map[string]any{"password": "another-long-password"}); w.Code != 200 {
		t.Fatalf("self reset: %d %s", w.Code, w.Body)
	}
	if w := e.as("admin@x.io", "GET", "/auth/me", nil); w.Code != 200 {
		t.Fatalf("admin's own session after self reset: %d", w.Code)
	}
	e.cookies["admin-other-browser"] = other
	if w := e.raw("admin-other-browser", "GET", "/auth/me", nil); w.Code != 401 {
		t.Fatalf("admin's other session after self reset: %d, want 401", w.Code)
	}
}

// An invite can't be used while its creator is disabled.
func TestInvite_DisabledCreatorsInvitesDontWork(t *testing.T) {
	e := newTenv(t)
	if _, err := e.store.CreateUser(context.Background(), "admin2@x.io", "Admin2", "hunter22hunter22", "admin", e.group.ID); err != nil {
		t.Fatal(err)
	}
	w := e.as("admin2@x.io", "POST", "/console/api/v1/invites", map[string]any{"role": "admin", "group_id": e.group.ID, "ttl_hours": 24})
	if w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	token, _ := strings.CutPrefix(decodeInto[struct{ URL string }](t, w).URL, base+"/invite/")
	a2, _ := e.store.GetUserByEmail(context.Background(), "admin2@x.io")
	if w := e.as("admin@x.io", "PUT", "/console/api/v1/users/"+a2.ID, map[string]any{"disabled": true}); w.Code != 200 {
		t.Fatalf("disable: %d %s", w.Code, w.Body)
	}
	accept := map[string]string{"email": "late@x.io", "name": "Late", "password": "a-long-password"}
	if w := e.raw("", "POST", "/auth/invite/"+token, accept); w.Code == 201 {
		t.Fatal("a disabled admin's invite was accepted")
	}
	if info := decodeInto[struct{ Status string }](t, e.raw("", "GET", "/auth/invite/"+token, nil)); info.Status != "revoked" {
		t.Fatalf("status %q while the creator is disabled, want revoked", info.Status)
	}
	if w := e.as("admin@x.io", "PUT", "/console/api/v1/users/"+a2.ID, map[string]any{"disabled": false}); w.Code != 200 {
		t.Fatalf("enable: %d", w.Code)
	}
	if w := e.raw("", "POST", "/auth/invite/"+token, accept); w.Code != 201 {
		t.Fatalf("invite after re-enable: %d %s", w.Code, w.Body)
	}
}

// A retried disable (the first committed, then its revoke failed) still ends
// the sessions, and so does unlinking Google.
func TestUsers_RetriedDisableAndGoogleUnlinkEndSessions(t *testing.T) {
	e := newTenv(t)
	ctx := context.Background()
	if w := e.as("member@x.io", "GET", "/auth/me", nil); w.Code != 200 {
		t.Fatalf("me: %d", w.Code)
	}
	yes := true
	if _, err := e.store.UpdateUser(ctx, e.member.ID, repo.UserUpdate{Disabled: &yes}); err != nil { // the "first attempt"
		t.Fatal(err)
	}
	if w := e.as("admin@x.io", "PUT", "/console/api/v1/users/"+e.member.ID, map[string]any{"disabled": true}); w.Code != 200 {
		t.Fatalf("retry: %d %s", w.Code, w.Body)
	}
	e.as("admin@x.io", "PUT", "/console/api/v1/users/"+e.member.ID, map[string]any{"disabled": false})
	if w := e.as("member@x.io", "GET", "/auth/me", nil); w.Code != 401 {
		t.Fatalf("old session after a retried disable and enable: %d, want 401", w.Code)
	}

	delete(e.cookies, "member@x.io")
	if w := e.as("member@x.io", "GET", "/auth/me", nil); w.Code != 200 {
		t.Fatalf("fresh sign-in: %d", w.Code)
	}
	if err := e.store.MarkGoogleLinked(ctx, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if w := e.as("admin@x.io", "PUT", "/console/api/v1/users/"+e.member.ID, map[string]any{"google_linked": false}); w.Code != 200 {
		t.Fatalf("unlink: %d %s", w.Code, w.Body)
	}
	if w := e.as("member@x.io", "GET", "/auth/me", nil); w.Code != 401 {
		t.Fatalf("session after Google unlink: %d, want 401", w.Code)
	}
	// A retried unlink: the first one committed (google_linked is already
	// false), then its revoke failed. The retry must still end the sessions.
	delete(e.cookies, "member@x.io")
	if w := e.as("member@x.io", "GET", "/auth/me", nil); w.Code != 200 {
		t.Fatalf("fresh sign-in: %d", w.Code)
	}
	if w := e.as("admin@x.io", "PUT", "/console/api/v1/users/"+e.member.ID, map[string]any{"google_linked": false}); w.Code != 200 {
		t.Fatalf("retried unlink: %d %s", w.Code, w.Body)
	}
	if w := e.as("member@x.io", "GET", "/auth/me", nil); w.Code != 401 {
		t.Fatalf("session after a retried unlink: %d, want 401", w.Code)
	}
}

// The invite page and list agree with accept: a demoted or disabled creator's
// invites read as revoked.
func TestInvite_StatusFollowsTheCreator(t *testing.T) {
	e := newTenv(t)
	ctx := context.Background()
	a2, err := e.store.CreateUser(ctx, "admin2@x.io", "Admin2", "hunter22hunter22", "admin", e.group.ID)
	if err != nil {
		t.Fatal(err)
	}
	w := e.as("admin2@x.io", "POST", "/console/api/v1/invites", map[string]any{"role": "admin", "group_id": e.group.ID, "ttl_hours": 24})
	if w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	token, _ := strings.CutPrefix(decodeInto[struct{ URL string }](t, w).URL, base+"/invite/")
	status := func() string {
		return decodeInto[struct{ Status string }](t, e.raw("", "GET", "/auth/invite/"+token, nil)).Status
	}
	if s := status(); s != "active" {
		t.Fatalf("status %q", s)
	}
	if w := e.as("admin@x.io", "PUT", "/console/api/v1/users/"+a2.ID, map[string]any{"role": "member"}); w.Code != 200 {
		t.Fatalf("demote: %d %s", w.Code, w.Body)
	}
	if s := status(); s != "revoked" {
		t.Fatalf("status after demotion %q, want revoked", s)
	}
	if w := e.raw("", "POST", "/auth/invite/"+token, map[string]string{"email": "x@x.io", "name": "X", "password": "a-long-password"}); w.Code != 410 {
		t.Fatalf("accept after demotion: %d, want 410", w.Code)
	}
	list := decodeInto[[]struct{ ID, Status string }](t, e.as("admin@x.io", "GET", "/console/api/v1/invites", nil))
	if len(list) != 1 || list[0].Status != "revoked" {
		t.Fatalf("list %+v", list)
	}
}
