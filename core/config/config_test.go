package config

import (
	"strings"
	"testing"
)

func setBase(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("REDIS_URL", "redis://x")
	t.Setenv("ENCRYPTION_KEY", "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f")
	t.Setenv("BASE_URL", "https://gw.example.com/")
}

func TestLoad_Defaults(t *testing.T) {
	setBase(t)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != ":4000" || c.SpendRetentionDays != 90 || c.CookieInsecure {
		t.Fatalf("bad defaults: %+v", c)
	}
	if c.BaseURL != "https://gw.example.com" {
		t.Fatalf("trailing slash not trimmed: %q", c.BaseURL)
	}
	if len(c.EncryptionKey) != 32 || c.EncryptionKey[31] != 0x1f {
		t.Fatalf("key not decoded")
	}
}

func TestLoad_Rejects(t *testing.T) {
	for _, bad := range [][2]string{
		{"DATABASE_URL", ""}, {"REDIS_URL", ""}, {"BASE_URL", ""},
		{"ENCRYPTION_KEY", ""}, {"ENCRYPTION_KEY", "abcd"}, {"ENCRYPTION_KEY", strings.Repeat("zz", 32)},
		{"TRUSTED_PROXIES", "10.0.0.1"}, // an address, not a range
		{"SPEND_RETENTION_DAYS", "0"}, {"SPEND_RETENTION_DAYS", "-1"}, {"SPEND_RETENTION_DAYS", "ninety"},
	} {
		t.Run(bad[0]+"="+bad[1], func(t *testing.T) {
			setBase(t)
			t.Setenv(bad[0], bad[1])
			if _, err := Load(); err == nil || !strings.Contains(err.Error(), bad[0]) {
				t.Fatalf("err=%v, want one that names %s", err, bad[0])
			}
		})
	}
}

func TestLoad_Overrides(t *testing.T) {
	setBase(t)
	t.Setenv("PORT", "8080")
	t.Setenv("SPEND_RETENTION_DAYS", "1")
	t.Setenv("COOKIE_INSECURE", "true")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Addr != ":8080" || c.SpendRetentionDays != 1 || !c.CookieInsecure {
		t.Fatalf("%+v", c)
	}
}

func TestLoad_TrustedProxies(t *testing.T) {
	setBase(t)
	t.Setenv("TRUSTED_PROXIES", "10.0.0.0/8, 172.16.0.0/12")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.TrustedProxies) != 2 || c.TrustedProxies[1].String() != "172.16.0.0/12" {
		t.Fatalf("got %v", c.TrustedProxies)
	}
}

// Behind a TLS proxy an empty TRUSTED_PROXIES makes every client share the
// proxy's IP (one sign-in throttle bucket for everyone): startup must say so.
func TestWarnings_HTTPSWithoutTrustedProxies(t *testing.T) {
	setBase(t)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if w := c.Warnings(); len(w) != 1 || !strings.Contains(w[0], "TRUSTED_PROXIES") {
		t.Fatalf("warnings %q", w)
	}
	t.Setenv("TRUSTED_PROXIES", "172.10.169.3/32")
	if c, _ = Load(); len(c.Warnings()) != 0 {
		t.Fatalf("warned with proxies set: %q", c.Warnings())
	}
	t.Setenv("TRUSTED_PROXIES", "")
	t.Setenv("BASE_URL", "http://localhost:4000")
	if c, _ = Load(); len(c.Warnings()) != 0 {
		t.Fatalf("warned for plain-http local dev: %q", c.Warnings())
	}
}
