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

func TestKeys_ViewerCannotCreate(t *testing.T) {
	e := newTenv(t)
	if w := e.as("viewer@x.io", "POST", "/console/api/v1/keys", map[string]any{"alias": "k", "budget_type": "unlimited"}); w.Code != 403 {
		t.Fatalf("%d", w.Code)
	}
}

func TestKeys_ValidatesBudgetType(t *testing.T) {
	e := newTenv(t)
	if w := e.as("member@x.io", "POST", "/console/api/v1/keys", map[string]any{"alias": "k", "budget_type": "weekly"}); w.Code != 400 {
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

func TestKeys_ArchiveHidesKeyFromList(t *testing.T) {
	e := newTenv(t)
	c := decodeInto[created](t, e.as("member@x.io", "POST", "/console/api/v1/keys", map[string]any{"alias": "doomed", "budget_type": "unlimited"}))
	if w := e.as("member@x.io", "DELETE", "/console/api/v1/keys/"+c.Key.ID, nil); w.Code != 204 {
		t.Fatalf("revoke: %d %s", w.Code, w.Body)
	}
	if w := e.as("member@x.io", "POST", "/console/api/v1/keys/"+c.Key.ID+"/archive", nil); w.Code != 204 {
		t.Fatalf("archive: %d %s", w.Code, w.Body)
	}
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
	c := decodeInto[created](t, e.as("member@x.io", "POST", "/console/api/v1/keys", map[string]any{"alias": "old", "budget_type": "unlimited", "expires_at": past}))
	if w := e.as("member@x.io", "POST", "/console/api/v1/keys/"+c.Key.ID+"/archive", nil); w.Code != 204 {
		t.Fatalf("archive expired: %d %s", w.Code, w.Body)
	}
	list := decodeInto[[]repo.APIKey](t, e.as("member@x.io", "GET", "/console/api/v1/keys", nil))
	if len(list) != 0 {
		t.Fatalf("expired key still listed: %d", len(list))
	}
}

func TestKeys_ArchiveHidesGraceExpiredRotatedKey(t *testing.T) {
	e := newTenv(t)
	exp := time.Now().Add(2 * time.Second).UTC().Format(time.RFC3339)
	c := decodeInto[created](t, e.as("member@x.io", "POST", "/console/api/v1/keys", map[string]any{"alias": "rot", "budget_type": "unlimited", "expires_at": exp}))
	r := decodeInto[rotated](t, e.as("member@x.io", "POST", "/console/api/v1/keys/"+c.Key.ID+"/rotate", map[string]any{"grace_seconds": 60}))
	time.Sleep(3 * time.Second)
	if w := e.as("member@x.io", "POST", "/console/api/v1/keys/"+r.Old.ID+"/archive", nil); w.Code != 204 {
		t.Fatalf("archive grace-expired: %d %s", w.Code, w.Body)
	}
	list := decodeInto[[]repo.APIKey](t, e.as("member@x.io", "GET", "/console/api/v1/keys", nil))
	// only the new key remains
	if len(list) != 1 || list[0].ID != r.Key.ID {
		t.Fatalf("list after archive: %+v", list)
	}
}

func TestKeys_UpdateRejectsArchivedKey(t *testing.T) {
	e := newTenv(t)
	past := time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	c := decodeInto[created](t, e.as("member@x.io", "POST", "/console/api/v1/keys", map[string]any{"alias": "a", "budget_type": "unlimited", "expires_at": past}))
	if w := e.as("member@x.io", "POST", "/console/api/v1/keys/"+c.Key.ID+"/archive", nil); w.Code != 204 {
		t.Fatalf("archive: %d %s", w.Code, w.Body)
	}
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
	c := decodeInto[created](t, e.as("member@x.io", "POST", "/console/api/v1/keys", map[string]any{"alias": "spent", "budget_type": "unlimited"}))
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
	if w := e.as("member@x.io", "POST", "/console/api/v1/keys/"+c.Key.ID+"/archive", nil); w.Code != 204 {
		t.Fatalf("archive: %d %s", w.Code, w.Body)
	}
	after := decodeInto[out](t, e.as("admin@x.io", "GET", "/console/api/v1/spend?group_by=key&key_id="+c.Key.ID, nil))
	if len(after.Rows) != 1 || after.Rows[0].CostNanos != 123 {
		t.Fatalf("after: %+v", after)
	}
}

func TestKeys_ArchiveRejectsLiveKey(t *testing.T) {
	e := newTenv(t)
	c := decodeInto[created](t, e.as("member@x.io", "POST", "/console/api/v1/keys", map[string]any{"alias": "live", "budget_type": "unlimited"}))
	if w := e.as("member@x.io", "POST", "/console/api/v1/keys/"+c.Key.ID+"/archive", nil); w.Code != 400 {
		t.Fatalf("active archive: %d %s", w.Code, w.Body)
	}
	// rotate with grace so old key is live-rotating
	r := decodeInto[rotated](t, e.as("member@x.io", "POST", "/console/api/v1/keys/"+c.Key.ID+"/rotate", map[string]any{"grace_seconds": 3600}))
	if w := e.as("member@x.io", "POST", "/console/api/v1/keys/"+r.Old.ID+"/archive", nil); w.Code != 400 {
		t.Fatalf("live rotating archive: %d %s", w.Code, w.Body)
	}
}

func TestKeys_ViewerCannotArchive(t *testing.T) {
	e := newTenv(t)
	c := decodeInto[created](t, e.as("member@x.io", "POST", "/console/api/v1/keys", map[string]any{"alias": "k", "budget_type": "unlimited"}))
	if w := e.as("member@x.io", "DELETE", "/console/api/v1/keys/"+c.Key.ID, nil); w.Code != 204 {
		t.Fatalf("revoke: %d %s", w.Code, w.Body)
	}
	if w := e.as("viewer@x.io", "POST", "/console/api/v1/keys/"+c.Key.ID+"/archive", nil); w.Code != 403 {
		t.Fatalf("viewer archive: %d %s", w.Code, w.Body)
	}
}
