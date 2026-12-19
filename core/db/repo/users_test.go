package repo_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"tollgate/core/db/dbtest"
	"tollgate/core/db/repo"
)

func TestCountUsers(t *testing.T) {
	s, g := newStore(t)
	ctx := context.Background()
	if n, err := s.CountUsers(ctx); err != nil || n != 0 {
		t.Fatalf("empty: %d %v", n, err)
	}
	s.CreateUser(ctx, "a@x.io", "A", "hunter22hunter22", "member", g.ID)
	s.CreateUser(ctx, "b@x.io", "B", "hunter22hunter22", "viewer", g.ID)
	if n, err := s.CountUsers(ctx); err != nil || n != 2 {
		t.Fatalf("two: %d %v", n, err)
	}
}

func TestBootstrapAdmin_OnlyOnEmptyTable(t *testing.T) {
	s, g := newStore(t)
	ctx := context.Background()
	u, err := s.BootstrapAdmin(ctx, " Root@X.io ", "Root", "hunter22hunter22")
	if err != nil {
		t.Fatal(err)
	}
	if u.Email != "root@x.io" || u.Role != "admin" || u.GroupID != g.ID || !repo.CheckPassword(u, "hunter22hunter22") {
		t.Fatalf("got %+v", u)
	}
	if _, err := s.BootstrapAdmin(ctx, "other@x.io", "Other", "hunter22hunter22"); !errors.Is(err, repo.ErrAlreadySetUp) {
		t.Fatalf("second bootstrap: %v", err)
	}

	s2, g2 := newStore(t) // any existing user blocks it, not just an admin
	s2.CreateUser(ctx, "m@x.io", "M", "hunter22hunter22", "member", g2.ID)
	if _, err := s2.BootstrapAdmin(ctx, "root@x.io", "Root", "hunter22hunter22"); !errors.Is(err, repo.ErrAlreadySetUp) {
		t.Fatalf("with a member: %v", err)
	}
}

func TestBootstrapAdmin_ConcurrentSingleWinner(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	// More callers than CPUs, so bcrypt finishes in waves and the inserts overlap;
	// without the advisory lock this test fails most runs.
	errs := make([]error, 16)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() { _, errs[i] = s.BootstrapAdmin(ctx, fmt.Sprintf("root%d@x.io", i), "Root", "hunter22hunter22") })
	}
	wg.Wait()
	wins := 0
	for _, err := range errs {
		if err == nil {
			wins++
		} else if !errors.Is(err, repo.ErrAlreadySetUp) {
			t.Errorf("loser: %v", err)
		}
	}
	if n, _ := s.CountUsers(ctx); wins != 1 || n != 1 {
		t.Fatalf("wins=%d users=%d", wins, n)
	}
}

func newStore(t *testing.T) (*repo.Store, *repo.Group) {
	s := repo.New(dbtest.New(t))
	g, err := s.GetGroupByName(context.Background(), "default")
	if err != nil {
		t.Fatal(err)
	}
	return s, g
}

func TestCreateUser_LowercasesAndHashes(t *testing.T) {
	s, g := newStore(t)
	ctx := context.Background()
	u, err := s.CreateUser(ctx, "Kyle@Example.COM", "Kyle", "hunter22hunter22", "admin", g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if u.Email != "kyle@example.com" || u.PasswordHash == "hunter22hunter22" {
		t.Fatalf("got %+v", u)
	}
	if !repo.CheckPassword(u, "hunter22hunter22") || repo.CheckPassword(u, "wrong") {
		t.Fatal("password check broken")
	}
	if _, err := s.CreateUser(ctx, "kyle@example.com", "Dup", "hunter22hunter22", "member", g.ID); !errors.Is(err, repo.ErrConflict) {
		t.Fatalf("want ErrConflict, got %v", err)
	}
}

func TestUpdateUser_Partial(t *testing.T) {
	s, g := newStore(t)
	ctx := context.Background()
	u, _ := s.CreateUser(ctx, "a@x.io", "A", "hunter22hunter22", "member", g.ID)
	role, disabled := "viewer", true
	got, err := s.UpdateUser(ctx, u.ID, repo.UserUpdate{Role: &role, Disabled: &disabled})
	if err != nil {
		t.Fatal(err)
	}
	if got.Role != "viewer" || !got.Disabled || got.Name != "A" || got.ExtraModels == nil || len(got.ExtraModels) != 0 {
		t.Fatalf("got %+v", got)
	}
	got, _ = s.UpdateUser(ctx, u.ID, repo.UserUpdate{ExtraModels: &[]string{"m"}})
	got, _ = s.UpdateUser(ctx, u.ID, repo.UserUpdate{Role: &role}) // nil extra_models keeps the list
	if len(got.ExtraModels) != 1 || got.ExtraModels[0] != "m" {
		t.Fatalf("extra_models not kept: %+v", got)
	}
	if got, _ = s.UpdateUser(ctx, u.ID, repo.UserUpdate{ExtraModels: &[]string{}}); len(got.ExtraModels) != 0 {
		t.Fatalf("[] should clear: %+v", got)
	}
	if _, err := s.GetUser(ctx, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestUpdateUser_Password(t *testing.T) {
	s, g := newStore(t)
	ctx := context.Background()
	u, _ := s.CreateUser(ctx, "a@x.io", "A", "hunter22hunter22", "member", g.ID)
	ptr := func(s string) *string { return &s }
	got, err := s.UpdateUser(ctx, u.ID, repo.UserUpdate{Password: ptr("brand-new-pw-1")})
	if err != nil {
		t.Fatal(err)
	}
	if !repo.CheckPassword(got, "brand-new-pw-1") || repo.CheckPassword(got, "hunter22hunter22") {
		t.Fatalf("reset: %+v", got)
	}
	if got, err = s.UpdateUser(ctx, u.ID, repo.UserUpdate{}); err != nil || !repo.CheckPassword(got, "brand-new-pw-1") {
		t.Fatalf("absent password changed it: %+v %v", got, err)
	}
	if got, err = s.UpdateUser(ctx, u.ID, repo.UserUpdate{Password: ptr("")}); err != nil || !repo.CheckPassword(got, "brand-new-pw-1") {
		t.Fatalf("empty password changed it: %+v %v", got, err)
	}
}

func TestCreatePendingUser(t *testing.T) {
	s, g := newStore(t)
	ctx := context.Background()
	u, err := s.CreatePendingUser(ctx, " New@X.io ", "New")
	if err != nil {
		t.Fatal(err)
	}
	if !u.Pending || u.Role != "member" || u.GroupID != g.ID || u.Email != "new@x.io" {
		t.Fatalf("got %+v", u)
	}
	if u.HasPassword || repo.CheckPassword(u, "hunter22hunter22") || repo.CheckPassword(u, "") {
		t.Fatalf("a Google-created account has no usable password: %+v", u)
	}
	if _, err := s.CreatePendingUser(ctx, "new@x.io", "Dup"); !errors.Is(err, repo.ErrConflict) {
		t.Fatalf("duplicate: %v", err)
	}
}

func TestCreateUser_NotPending(t *testing.T) {
	s, g := newStore(t)
	u, err := s.CreateUser(context.Background(), "a@x.io", "A", "hunter22hunter22", "member", g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if u.Pending {
		t.Fatal("existing creation paths must stay active")
	}
}

func TestUpdateUser_Pending(t *testing.T) {
	s, g := newStore(t)
	ctx := context.Background()
	u, _ := s.CreateUser(ctx, "p@x.io", "P", "hunter22hunter22", "member", g.ID)
	yes, no := true, false
	if v, err := s.UpdateUser(ctx, u.ID, repo.UserUpdate{Pending: &yes}); err != nil || !v.Pending {
		t.Fatalf("set: %v %+v", err, v)
	}
	if v, err := s.UpdateUser(ctx, u.ID, repo.UserUpdate{}); err != nil || !v.Pending {
		t.Fatalf("absent must not change: %v %+v", err, v)
	}
	if v, err := s.UpdateUser(ctx, u.ID, repo.UserUpdate{Pending: &no}); err != nil || v.Pending {
		t.Fatalf("clear: %v %+v", err, v)
	}
}

func TestCreateUser_NotGoogleLinked(t *testing.T) {
	s, g := newStore(t)
	u, err := s.CreateUser(context.Background(), "a@x.io", "A", "hunter22hunter22", "member", g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if u.GoogleLinked {
		t.Fatal("password/invite/admin accounts start unlinked")
	}
}

func TestCreatePendingUser_MarksLinked(t *testing.T) {
	s, _ := newStore(t)
	u, err := s.CreatePendingUser(context.Background(), "g@x.io", "G")
	if err != nil {
		t.Fatal(err)
	}
	if !u.GoogleLinked {
		t.Fatal("Google-created accounts must be linked so re-sign-in skips the password wall")
	}
}

func TestMarkGoogleLinked(t *testing.T) {
	s, g := newStore(t)
	ctx := context.Background()
	u, _ := s.CreateUser(ctx, "m@x.io", "M", "hunter22hunter22", "member", g.ID)
	if err := s.MarkGoogleLinked(ctx, u.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetUserByEmail(ctx, "m@x.io")
	if err != nil || !got.GoogleLinked {
		t.Fatalf("after mark: %v %+v", err, got)
	}
}

func TestUpdateUser_GoogleLinkedAndHasPassword(t *testing.T) {
	s, _ := newStore(t)
	ctx := context.Background()
	u, _ := s.CreatePendingUser(ctx, "g2@x.io", "G")
	no, pw := false, "a-new-password-123"
	v, err := s.UpdateUser(ctx, u.ID, repo.UserUpdate{Password: &pw})
	if err != nil || !v.HasPassword || !v.GoogleLinked || !repo.CheckPassword(v, pw) {
		t.Fatalf("set password: %v %+v", err, v)
	}
	if v, err = s.UpdateUser(ctx, u.ID, repo.UserUpdate{}); err != nil || !v.GoogleLinked {
		t.Fatalf("absent must not change: %v %+v", err, v)
	}
	if v, err = s.UpdateUser(ctx, u.ID, repo.UserUpdate{GoogleLinked: &no}); err != nil || v.GoogleLinked {
		t.Fatalf("unlink: %v %+v", err, v)
	}
}

func TestDeleteUser(t *testing.T) {
	s, g := newStore(t)
	ctx := context.Background()
	admin, _ := s.CreateUser(ctx, "admin@x.io", "A", "hunter22hunter22", "admin", g.ID)

	// No history: removed, playground sessions with it.
	fresh, _ := s.CreatePendingUser(ctx, "fresh@x.io", "F")
	if _, err := s.CreatePlaygroundSession(ctx, fresh.ID, "p", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ctx, fresh.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetUser(ctx, fresh.ID); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("still there: %v", err)
	}
	if err := s.DeleteUser(ctx, fresh.ID); !errors.Is(err, repo.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}

	// Accepted an invite: removed; the invite stays used but forgets by whom.
	token, inv, err := s.CreateInvite(ctx, admin.ID, "member", g.ID, "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	invited, err := s.AcceptInvite(ctx, token, "inv@x.io", "I", "hunter22hunter22")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteUser(ctx, invited.ID); err != nil {
		t.Fatalf("invited user: %v", err)
	}
	invs, _ := s.ListInvites(ctx)
	for _, i := range invs {
		if i.ID == inv.ID && (i.UsedBy != nil || i.UsedAt == nil) {
			t.Fatalf("invite after delete: %+v", i)
		}
	}

	// History: owns a key (even an archived one carries spend), or created an invite.
	withKey, _ := s.CreateUser(ctx, "key@x.io", "K", "hunter22hunter22", "member", g.ID)
	if _, _, err := s.CreateKey(ctx, withKey.ID, repo.KeyInput{Alias: "k", GroupID: g.ID, BudgetType: "unlimited"}); err != nil {
		t.Fatal(err)
	}
	for _, u := range []*repo.User{withKey, admin} {
		if err := s.DeleteUser(ctx, u.ID); !errors.Is(err, repo.ErrUserHasHistory) {
			t.Fatalf("%s: got %v, want ErrUserHasHistory", u.Email, err)
		}
		if _, err := s.GetUser(ctx, u.ID); err != nil {
			t.Fatalf("%s must survive a refused delete: %v", u.Email, err)
		}
	}
}
