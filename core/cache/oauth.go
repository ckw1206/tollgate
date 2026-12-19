package cache

import (
	"context"
	"time"
)

// SetGoogleState stores a one-shot OAuth state nonce with the flow's PKCE code
// verifier, which stays server-side. ConsumeGoogleState reads and deletes it
// atomically, so a replayed callback can't reuse a state.
func (c *Cache) SetGoogleState(ctx context.Context, state, verifier string, ttl time.Duration) error {
	return c.rdb.Set(ctx, "oauth:state:"+state, verifier, ttl).Err()
}

// ConsumeGoogleState returns the state's PKCE verifier; ok is false when the
// state is unknown, expired or already used.
func (c *Cache) ConsumeGoogleState(ctx context.Context, state string) (verifier string, ok bool) {
	v, err := c.rdb.GetDel(ctx, "oauth:state:"+state).Result()
	return v, err == nil && v != ""
}
