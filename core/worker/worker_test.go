package worker

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

// Budget resets and log pruning run on Every: once at startup, then on
// schedule, whether or not a run failed, until shutdown.
func TestEvery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		start := time.Now()
		runs := make(chan time.Duration, 10)
		Every(ctx, "job", time.Minute, func(context.Context) error {
			runs <- time.Since(start)
			return errors.New("database is down")
		})
		for _, want := range []time.Duration{0, time.Minute, 2 * time.Minute} {
			if got := <-runs; got != want {
				t.Fatalf("ran at %v, want %v", got, want)
			}
		}
		cancel()
		time.Sleep(time.Hour)
		if len(runs) != 0 {
			t.Fatalf("%d runs after shutdown", len(runs))
		}
	})
}
