package cache

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// Sessions are keyed by the hash of the cookie token, so a Redis dump doesn't hand out live sessions.
// Each user also has an index of their session hashes (sess:user:<id>), so
// disabling the user or resetting their password can end every session.
func (c *Cache) SetSession(ctx context.Context, tokenHash, userID string, ttl time.Duration) error {
	return indexSessionScript.Run(ctx, c.rdb, []string{"sess:" + tokenHash, "sess:user:" + userID},
		userID, tokenHash, ttl.Milliseconds(), 1, 1).Err()
}

// indexSessionScript optionally creates a session (ARGV[4] == 1), then adds it
// to the user's index. On sign-in (ARGV[5] == 1) hashes whose session has
// expired are pruned. The index's TTL is only ever extended, so it outlives
// every session in it.
var indexSessionScript = redis.NewScript(`
if ARGV[4] == '1' then
  redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[3])
end
redis.call('SADD', KEYS[2], ARGV[2])
if ARGV[5] == '1' then
  for _, h in ipairs(redis.call('SMEMBERS', KEYS[2])) do
    if redis.call('EXISTS', 'sess:' .. h) == 0 then redis.call('SREM', KEYS[2], h) end
  end
end
if redis.call('PTTL', KEYS[2]) < tonumber(ARGV[3]) then
  redis.call('PEXPIRE', KEYS[2], ARGV[3])
end
return 0`)

// sessionsIndexedKey marks that IndexSessions has run. It lives outside the
// sess:* namespace so the scan never mistakes it for a session.
const sessionsIndexedKey = "tollgate:sessions-indexed:v1"

// IndexSessions adds sessions that predate the per-user index to it, so that
// revoking a user's sessions reaches them too. It runs once (a marker key
// records it) and is idempotent if interrupted; every session created after
// the upgrade is indexed by SetSession.
func (c *Cache) IndexSessions(ctx context.Context) (int, error) {
	if done, err := c.rdb.Exists(ctx, sessionsIndexedKey).Result(); err != nil || done == 1 {
		return 0, err
	}
	n := 0
	iter := c.rdb.Scan(ctx, 0, "sess:*", 500).Iterator()
	for iter.Next(ctx) {
		key := iter.Val()
		hash, ok := strings.CutPrefix(key, "sess:")
		if !ok || strings.HasPrefix(hash, "user:") {
			continue
		}
		id, err := c.rdb.Get(ctx, key).Result()
		if errors.Is(err, redis.Nil) {
			continue // expired since the scan saw it
		} else if err != nil {
			return n, err
		}
		ttl, err := c.rdb.PTTL(ctx, key).Result()
		if err != nil {
			return n, err
		}
		if ttl <= 0 {
			continue
		}
		if err := indexSessionScript.Run(ctx, c.rdb, []string{key, "sess:user:" + id}, id, hash, ttl.Milliseconds(), 0, 0).Err(); err != nil {
			return n, err
		}
		n++
	}
	if err := iter.Err(); err != nil {
		return n, err
	}
	return n, c.rdb.Set(ctx, sessionsIndexedKey, "1", 0).Err()
}

func (c *Cache) GetSession(ctx context.Context, tokenHash string) (string, error) {
	id, err := c.rdb.Get(ctx, "sess:"+tokenHash).Result()
	if errors.Is(err, redis.Nil) {
		return "", nil
	}
	return id, err
}

var delSessionScript = redis.NewScript(`
local id = redis.call('GET', KEYS[1])
redis.call('DEL', KEYS[1])
if id then redis.call('SREM', 'sess:user:' .. id, ARGV[1]) end
return 0`)

func (c *Cache) DelSession(ctx context.Context, tokenHash string) error {
	return delSessionScript.Run(ctx, c.rdb, []string{"sess:" + tokenHash}, tokenHash).Err()
}

// The scripts touch keys derived from their arguments (sess:<hash>,
// sess:user:<id>), which standalone Redis allows and Redis Cluster would not:
// Tollgate runs one instance against one standalone Redis.
//
// revokeUserSessionsScript deletes every session in a user's index except
// ARGV[1] (the caller's own, when an admin resets their own password).
var revokeUserSessionsScript = redis.NewScript(`
local n = 0
for _, h in ipairs(redis.call('SMEMBERS', KEYS[1])) do
  if h ~= ARGV[1] then
    n = n + redis.call('DEL', 'sess:' .. h)
    redis.call('SREM', KEYS[1], h)
  end
end
return n`)

// RevokeUserSessions ends all of userID's console sessions except keepHash
// ("" keeps none). Until IndexSessions has finished, sessions from before the
// index may not be in it yet, so it also scans for them.
func (c *Cache) RevokeUserSessions(ctx context.Context, userID, keepHash string) error {
	// Read the marker first: a backfill finishing between the index revoke and
	// a later check could add a session to the index after we read it.
	indexed, err := c.rdb.Exists(ctx, sessionsIndexedKey).Result()
	if err != nil {
		return err
	}
	if err := revokeUserSessionsScript.Run(ctx, c.rdb, []string{"sess:user:" + userID}, keepHash).Err(); err != nil {
		return err
	}
	if indexed == 1 {
		return nil
	}
	iter := c.rdb.Scan(ctx, 0, "sess:*", 500).Iterator()
	for iter.Next(ctx) {
		hash, _ := strings.CutPrefix(iter.Val(), "sess:")
		if strings.HasPrefix(hash, "user:") || hash == keepHash {
			continue
		}
		id, err := c.rdb.Get(ctx, iter.Val()).Result()
		if errors.Is(err, redis.Nil) {
			continue // expired since the scan saw it
		} else if err != nil {
			return err // fail loudly: a skipped session would survive the revoke
		}
		if id == userID {
			if err := c.DelSession(ctx, hash); err != nil {
				return err
			}
		}
	}
	return iter.Err()
}
