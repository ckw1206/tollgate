package cache

import (
	"context"
	"testing"
)

// A negative reservation would make the scope look under-used, admitting
// requests past the cap, and a later Settle could then pin the scope. Reserve
// and Release must refuse negative amounts outright.
func TestReserve_RejectsNegativeAmounts(t *testing.T) {
	c, _ := newTest(t)
	ctx := context.Background()
	if _, _, err := c.Reserve(ctx, "group", "g1", -1, 0); err == nil {
		t.Fatal("negative cost reservation accepted")
	}
	if _, _, err := c.Reserve(ctx, "group", "g1", 0, -1); err == nil {
		t.Fatal("negative TPM reservation accepted")
	}
	if cost, tpm, _ := c.Reserved(ctx, "group", "g1"); cost != 0 || tpm != 0 {
		t.Fatalf("refused reservation must leave nothing behind: cost=%d tpm=%d", cost, tpm)
	}
}

func TestReleaseAndSettle_RejectNegativeAmounts(t *testing.T) {
	c, _ := newTest(t)
	ctx := context.Background()
	c.Reserve(ctx, "group", "g1", 100, 0)
	if err := c.Release(ctx, "group", "g1", -50, 0); err == nil {
		t.Fatal("negative release accepted")
	}
	if err := c.Settle(ctx, "group", "g1", -50, 0); err == nil {
		t.Fatal("negative settle accepted")
	}
	if cost, _, _ := c.Reserved(ctx, "group", "g1"); cost != 100 {
		t.Fatalf("refused release/settle must not change the reservation, got %d", cost)
	}
}
