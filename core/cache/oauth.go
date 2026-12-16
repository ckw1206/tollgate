package cache

import (
	"context"
	"time"
)

// SetGoogleState stores a one-shot OAuth state nonce. ConsumeGoogleState deletes
// on read, so a replayed callback can't reuse a state.
func (c *Cache) SetGoogleState(ctx context.Context, state string, ttl time.Duration) error {
	return c.rdb.Set(ctx, "oauth:state:"+state, "1", ttl).Err()
}

func (c *Cache) ConsumeGoogleState(ctx context.Context, state string) bool {
	n, err := c.rdb.Del(ctx, "oauth:state:"+state).Result()
	return err == nil && n > 0
}
