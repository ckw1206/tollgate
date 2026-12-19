package cache

import (
	"context"
	"time"

	"github.com/redis/go-redis/v9"

	"tollgate/core/db/repo"
)

const (
	LoginMaxFailures = 10
	LoginWindow      = 15 * time.Minute
)

// emailKey uses repo.NormalizeEmail, the same form GetUserByEmail looks up, so
// every variant that reaches an account shares that account's counter.
func emailKey(email string) string { return "loginfail:email:" + repo.NormalizeEmail(email) }

func ipKey(ip string) string { return "loginfail:ip:" + ip }

// loginAttemptScript reserves one sign-in attempt on every key, all or none, in
// one atomic step. It refuses (0) when any counter is already at the limit;
// otherwise it INCRs each one and starts its window when the key has no TTL yet
// (a fresh key, or one an older build left without an expiry).
var loginAttemptScript = redis.NewScript(`
local max = tonumber(ARGV[1])
for i = 1, #KEYS do
  if (tonumber(redis.call('GET', KEYS[i]) or '0') or 0) >= max then return 0 end
end
for i = 1, #KEYS do
  redis.call('INCR', KEYS[i])
  if redis.call('PTTL', KEYS[i]) < 0 then redis.call('PEXPIRE', KEYS[i], ARGV[2]) end
end
return 1
`)

// LoginAttempt reserves an attempt against both the IP and the email BEFORE the
// password is checked, so a parallel burst can't slip more than LoginMaxFailures
// guesses past a read-then-increment check. It returns false when either counter
// is at the limit; the caller must refuse without checking the password. A
// failed attempt simply keeps its reservation; call LoginSucceeded on success.
func (c *Cache) LoginAttempt(ctx context.Context, ip, email string) (bool, error) {
	n, err := loginAttemptScript.Run(ctx, c.rdb, []string{ipKey(ip), emailKey(email)},
		LoginMaxFailures, LoginWindow.Milliseconds()).Int()
	if err != nil {
		return false, err
	}
	return n == 1, nil
}

// loginSucceededScript clears the account's counter and hands back the IP's
// reservation, so successful sign-ins never count toward the IP's limit.
var loginSucceededScript = redis.NewScript(`
redis.call('DEL', KEYS[2])
if (tonumber(redis.call('GET', KEYS[1]) or '0') or 0) > 0 then redis.call('DECR', KEYS[1]) end
return 1
`)

// LoginSucceeded ends a successful attempt reserved by LoginAttempt.
func (c *Cache) LoginSucceeded(ctx context.Context, ip, email string) error {
	return loginSucceededScript.Run(ctx, c.rdb, []string{ipKey(ip), emailKey(email)}).Err()
}

func atoi(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}
