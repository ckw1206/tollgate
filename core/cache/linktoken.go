package cache

import (
	"context"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"
)

// Link tokens bridge the Google callback and the password-confirm step. They are
// persistent for their TTL (a typo'd password can be retried) and deleted only on a
// successful match, so a replayed token can't outlive the link.
func (c *Cache) SetLinkToken(ctx context.Context, token, userID string, ttl time.Duration) error {
	return c.rdb.Set(ctx, "link:tok:"+token, userID, ttl).Err()
}

func (c *Cache) GetLinkToken(ctx context.Context, token string) (string, bool) {
	id, err := c.rdb.Get(ctx, "link:tok:"+token).Result()
	if errors.Is(err, redis.Nil) {
		return "", false
	}
	if err != nil {
		return "", false
	}
	return id, true
}

func (c *Cache) DelLinkToken(ctx context.Context, token string) error {
	return c.rdb.Del(ctx, "link:tok:"+token).Err()
}
