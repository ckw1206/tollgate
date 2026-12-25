package consoleapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"tollgate/core/db/repo"
)

type created struct {
	Key repo.APIKey
	Raw string
}

func TestKeys_CreateReturnsRawOnceAndAuditsWithoutSecret(t *testing.T) {
	e := newTenv(t)
	w := e.as("member@x.io", "POST", "/console/api/v1/keys", map[string]any{"alias": "laptop", "budget_type": "unlimited"})
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	c := decodeInto[created](t, w)
	if !strings.HasPrefix(c.Raw, "tg-") || c.Key.UserID != e.member.ID || c.Key.GroupID != e.group.ID {
		t.Fatalf("%+v", c)
	}
	list := e.as("member@x.io", "GET", "/console/api/v1/keys", nil).Body.String()
	if strings.Contains(list, c.Raw) || strings.Contains(list, "key_hash") {
		t.Fatal("list leaks key material")
	}
	entries, _, _ := e.store.ListAudit(context.Background(), repo.AuditFilter{Action: "key.create", Limit: 10})
	if len(entries) != 1 || strings.Contains(string(entries[0].Details), c.Raw) {
		t.Fatalf("audit: %+v", entries)
	}
}

// Review Focus #1
func TestKeys_MemberCannotTouchOthersKey(t *testing.T) {
	e := newTenv(t)
	c := decodeInto[created](t, e.as("admin@x.io", "POST", "/console/api/v1/keys", map[string]any{"alias": "admin-key", "budget_type": "unlimited"}))
	id := c.Key.ID
	if w := e.as("member@x.io", "PUT", "/console/api/v1/keys/"+id, map[string]any{"alias": "pwned", "budget_type": "unlimited"}); w.Code != 404 {
		t.Fatalf("update other's key: %d", w.Code)
	}
	if w := e.as("member@x.io", "DELETE", "/console/api/v1/keys/"+id, nil); w.Code != 404 {
		t.Fatalf("revoke other's key: %d", w.Code)
	}
	if list := decodeInto[[]repo.APIKey](t, e.as("member@x.io", "GET", "/console/api/v1/keys", nil)); len(list) != 0 {
		t.Fatalf("member sees %d keys", len(list))
	}
	k, _ := e.store.GetKey(context.Background(), id)
	if k.Alias != "admin-key" || k.RevokedAt != nil {
		t.Fatalf("key modified: %+v", k)
	}
}

func TestKeys_MemberCannotMoveKeyToAnotherGroup(t *testing.T) {
	e := newTenv(t)
	other, _ := e.store.CreateGroup(context.Background(), repo.GroupInput{Name: "rich", BudgetType: "unlimited"})
	c := decodeInto[created](t, e.as("member@x.io", "POST", "/console/api/v1/keys", map[string]any{"alias": "k", "budget_type": "unlimited", "group_id": other.ID}))
	if c.Key.GroupID != e.group.ID {
		t.Fatal("member billed a key to another group")
	}
}

func TestKeys_Update(t *testing.T) {
	e := newTenv(t)
	other, _ := e.store.CreateGroup(context.Background(), repo.GroupInput{Name: "rich", BudgetType: "unlimited"})
	c := mkKey(t, e, "member@x.io", "k", nil)
	path := "/console/api/v1/keys/" + c.Key.ID
	for name, bad := range map[string]map[string]any{
		"no alias":        {"alias": "", "budget_type": "unlimited"},
		"unknown budget":  {"alias": "x", "budget_type": "weekly"},
		"negative budget": {"alias": "x", "budget_type": "total", "budget_nanos": -1},
	} {
		if w := e.as("member@x.io", "POST", "/console/api/v1/keys", bad); w.Code != 400 {
			t.Errorf("create with %s: %d", name, w.Code)
		}
		if w := e.as("member@x.io", "PUT", path, bad); w.Code != 400 {
			t.Errorf("update with %s: %d", name, w.Code)
		}
	}
	put := func(who string, body map[string]any) repo.APIKey {
		t.Helper()
		w := e.as(who, "PUT", path, body)
		if w.Code != 200 {
			t.Fatalf("%s %v: %d %s", who, body, w.Code, w.Body)
		}
		return decodeInto[repo.APIKey](t, w)
	}
	edit := map[string]any{"alias": "renamed", "budget_type": "total", "budget_nanos": 5}
	if k := put("member@x.io", edit); k.Alias != "renamed" || k.BudgetType != "total" || k.BudgetNanos != 5 || k.GroupID != e.group.ID {
		t.Fatalf("own edit: %+v", k)
	}
	// Who pays is the admin's call: a member's group_id is ignored, an admin's applies,
	// and leaving it out keeps the current group.
	edit["group_id"] = other.ID
	if k := put("member@x.io", edit); k.GroupID != e.group.ID {
		t.Fatal("member moved their key to another group's budget")
	}
	if k := put("admin@x.io", edit); k.GroupID != other.ID || k.UserID != e.member.ID {
		t.Fatalf("admin move: %+v", k)
	}
	delete(edit, "group_id")
	if k := put("admin@x.io", edit); k.GroupID != other.ID {
		t.Fatalf("absent group_id moved the key: %+v", k)
	}
}

func TestKeys_ViewerCannotCreate(t *testing.T) {
	e := newTenv(t)
	if w := e.as("viewer@x.io", "POST", "/console/api/v1/keys", map[string]any{"alias": "k", "budget_type": "unlimited"}); w.Code != 403 {
		t.Fatalf("%d", w.Code)
	}
}

type rotated struct {
	Raw string
	Key repo.APIKey
	Old repo.APIKey
}

func TestKeys_Rotate(t *testing.T) {
	e := newTenv(t)
	mine := decodeInto[created](t, e.as("member@x.io", "POST", "/console/api/v1/keys", map[string]any{"alias": "ci", "budget_type": "unlimited"}))
	theirs := decodeInto[created](t, e.as("admin@x.io", "POST", "/console/api/v1/keys", map[string]any{"alias": "adm", "budget_type": "unlimited"}))
	path := func(id string) string { return "/console/api/v1/keys/" + id + "/rotate" }

	for _, body := range []any{map[string]any{}, map[string]any{"grace_seconds": -1}, map[string]any{"grace_seconds": 604801}} {
		if w := e.as("member@x.io", "POST", path(mine.Key.ID), body); w.Code != 400 {
			t.Fatalf("bad grace %v: %d", body, w.Code)
		}
	}
	if w := e.as("member@x.io", "POST", path(theirs.Key.ID), map[string]any{"grace_seconds": 3600}); w.Code != 404 {
		t.Fatalf("member rotated admin's key: %d", w.Code)
	}
	if w := e.as("viewer@x.io", "POST", path(mine.Key.ID), map[string]any{"grace_seconds": 3600}); w.Code != 403 {
		t.Fatalf("viewer: %d", w.Code)
	}

	w := e.as("member@x.io", "POST", path(mine.Key.ID), map[string]any{"grace_seconds": 3600})
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	r := decodeInto[rotated](t, w)
	if !strings.HasPrefix(r.Raw, "tg-") || r.Key.Alias != "ci" || r.Old.Alias != "ci (rotated)" || r.Old.RotatedAt == nil {
		t.Fatalf("%+v", r)
	}
	if w := e.as("member@x.io", "POST", path(mine.Key.ID), map[string]any{"grace_seconds": 3600}); w.Code != 400 {
		t.Fatalf("rotating a rotated key: %d", w.Code)
	}
	// The server, not just the UI, refuses edits that would push the grace expiry out.
	if w := e.as("member@x.io", "PUT", "/console/api/v1/keys/"+r.Old.ID, map[string]any{"alias": "x", "budget_type": "unlimited", "expires_at": nil}); w.Code != 400 {
		t.Fatalf("edited a rotated key: %d", w.Code)
	}
	if k, _ := e.store.GetKey(context.Background(), r.Old.ID); k.ExpiresAt == nil || k.Alias != "ci (rotated)" {
		t.Fatalf("rotated key changed: %+v", k)
	}
	entries, _, _ := e.store.ListAudit(context.Background(), repo.AuditFilter{Action: "key.rotate", Limit: 10})
	if len(entries) != 1 || strings.Contains(string(entries[0].Details), r.Raw) {
		t.Fatalf("audit: %+v", entries)
	}
}

func TestKeys_AdminRotateKeepsOwner(t *testing.T) {
	e := newTenv(t)
	c := decodeInto[created](t, e.as("member@x.io", "POST", "/console/api/v1/keys", map[string]any{"alias": "m", "budget_type": "unlimited"}))
	r := decodeInto[rotated](t, e.as("admin@x.io", "POST", "/console/api/v1/keys/"+c.Key.ID+"/rotate", map[string]any{"grace_seconds": 0}))
	if r.Key.UserID != e.member.ID || r.Old.RevokedAt == nil {
		t.Fatalf("owner=%s revoked=%v", r.Key.UserID, r.Old.RevokedAt)
	}
}

func TestMe_ReturnsBuildVersion(t *testing.T) {
	e := newTenv(t)
	type server struct {
		ServerName string `json:"server_name"`
		Version    string
		Commit     string
	}
	me := decodeInto[struct{ Server server }](t, e.as("viewer@x.io", "GET", "/auth/me", nil))
	if me.Server.Version != "v0.0.0-test" || len(me.Server.Commit) != 40 || me.Server.ServerName == "" {
		t.Fatalf("%+v", me.Server)
	}
}

func mkKey(t *testing.T, e *tenv, who, alias string, expiresAt any) created {
	t.Helper()
	body := map[string]any{"alias": alias, "budget_type": "unlimited"}
	if expiresAt != nil {
		body["expires_at"] = expiresAt
	}
	return decodeInto[created](t, e.as(who, "POST", "/console/api/v1/keys", body))
}

func mustArchive(t *testing.T, e *tenv, who, id string, want int) {
	t.Helper()
	if w := e.as(who, "POST", "/console/api/v1/keys/"+id+"/archive", nil); w.Code != want {
		t.Fatalf("archive %s: %d %s", id, w.Code, w.Body)
	}
}

func TestKeys_ArchiveHidesKeyFromList(t *testing.T) {
	e := newTenv(t)
	c := mkKey(t, e, "member@x.io", "doomed", nil)
	if w := e.as("member@x.io", "DELETE", "/console/api/v1/keys/"+c.Key.ID, nil); w.Code != 204 {
		t.Fatalf("revoke: %d %s", w.Code, w.Body)
	}
	mustArchive(t, e, "member@x.io", c.Key.ID, 204)
	memberList := decodeInto[[]repo.APIKey](t, e.as("member@x.io", "GET", "/console/api/v1/keys", nil))
	if len(memberList) != 0 {
		t.Fatalf("member still sees %d keys", len(memberList))
	}
	adminList := decodeInto[[]repo.APIKey](t, e.as("admin@x.io", "GET", "/console/api/v1/keys", nil))
	if len(adminList) != 0 {
		t.Fatalf("admin still sees %d keys", len(adminList))
	}
	entries, _, err := e.store.ListAudit(context.Background(), repo.AuditFilter{Action: "key.archive", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("audit entries: %+v", entries)
	}
	d := string(entries[0].Details)
	if !strings.Contains(d, c.Key.ID) || !strings.Contains(d, "doomed") || strings.Contains(d, "key_hash") || strings.Contains(d, c.Raw) {
		t.Fatalf("audit details leak/missing: %s", d)
	}
}

func TestKeys_ArchiveHidesExpiredKey(t *testing.T) {
	e := newTenv(t)
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	c := mkKey(t, e, "member@x.io", "old", past)
	mustArchive(t, e, "member@x.io", c.Key.ID, 204)
	list := decodeInto[[]repo.APIKey](t, e.as("member@x.io", "GET", "/console/api/v1/keys", nil))
	if len(list) != 0 {
		t.Fatalf("expired key still listed: %d", len(list))
	}
}

func TestKeys_ArchiveHidesGraceExpiredRotatedKey(t *testing.T) {
	e := newTenv(t)
	c := mkKey(t, e, "member@x.io", "rot", nil)
	r := decodeInto[rotated](t, e.as("member@x.io", "POST", "/console/api/v1/keys/"+c.Key.ID+"/rotate", map[string]any{"grace_seconds": 1}))
	time.Sleep(time.Until(*r.Old.ExpiresAt) + time.Millisecond)
	mustArchive(t, e, "member@x.io", r.Old.ID, 204)
	list := decodeInto[[]repo.APIKey](t, e.as("member@x.io", "GET", "/console/api/v1/keys", nil))
	// only the new key remains
	if len(list) != 1 || list[0].ID != r.Key.ID {
		t.Fatalf("list after archive: %+v", list)
	}
}

func TestKeys_UpdateRejectsArchivedKey(t *testing.T) {
	e := newTenv(t)
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	c := mkKey(t, e, "member@x.io", "a", past)
	mustArchive(t, e, "member@x.io", c.Key.ID, 204)
	future := time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)
	w := e.as("member@x.io", "PUT", "/console/api/v1/keys/"+c.Key.ID, map[string]any{
		"alias": "k", "budget_type": "total", "budget_nanos": 0, "expires_at": future,
	})
	if w.Code != 400 {
		t.Fatalf("update archived: %d %s", w.Code, w.Body)
	}
}

func TestKeys_ArchiveKeepsLedger(t *testing.T) {
	e := newTenv(t)
	ctx := context.Background()
	c := mkKey(t, e, "member@x.io", "spent", nil)
	if w := e.as("member@x.io", "DELETE", "/console/api/v1/keys/"+c.Key.ID, nil); w.Code != 204 {
		t.Fatalf("revoke: %d %s", w.Code, w.Body)
	}
	m, _ := e.store.CreateModel(ctx, repo.ModelInput{Name: "ledger-m", Provider: "openai", UpstreamModel: "ledger-m", Enabled: true, Extra: json.RawMessage(`{}`)})
	if _, err := e.store.RecordSpend(ctx, []repo.SpendRecord{{KeyID: c.Key.ID, UserID: e.member.ID, GroupID: e.group.ID, ModelID: m.ID, ModelName: "ledger-m", Provider: "openai", Status: "success", HTTPStatus: 200, CostNanos: 123, CreatedAt: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	type out struct{ Rows []repo.SpendRow }
	before := decodeInto[out](t, e.as("admin@x.io", "GET", "/console/api/v1/spend?group_by=key&key_id="+c.Key.ID, nil))
	if len(before.Rows) != 1 || before.Rows[0].CostNanos != 123 {
		t.Fatalf("before: %+v", before)
	}
	mustArchive(t, e, "member@x.io", c.Key.ID, 204)
	after := decodeInto[out](t, e.as("admin@x.io", "GET", "/console/api/v1/spend?group_by=key&key_id="+c.Key.ID, nil))
	if len(after.Rows) != 1 || after.Rows[0].CostNanos != 123 {
		t.Fatalf("after: %+v", after)
	}
}

func TestKeys_ArchiveRejectsLiveKey(t *testing.T) {
	e := newTenv(t)
	c := mkKey(t, e, "member@x.io", "live", nil)
	mustArchive(t, e, "member@x.io", c.Key.ID, 400)
	// rotate with grace so old key is live-rotating
	r := decodeInto[rotated](t, e.as("member@x.io", "POST", "/console/api/v1/keys/"+c.Key.ID+"/rotate", map[string]any{"grace_seconds": 3600}))
	mustArchive(t, e, "member@x.io", r.Old.ID, 400)
}

func TestKeys_ViewerCannotArchive(t *testing.T) {
	e := newTenv(t)
	c := mkKey(t, e, "member@x.io", "k", nil)
	if w := e.as("member@x.io", "DELETE", "/console/api/v1/keys/"+c.Key.ID, nil); w.Code != 204 {
		t.Fatalf("revoke: %d %s", w.Code, w.Body)
	}
	mustArchive(t, e, "viewer@x.io", c.Key.ID, 403)
}
