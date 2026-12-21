package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSessionCookie(t *testing.T) {
	expiry := time.Unix(1800000000, 0).UTC()
	for _, address := range []string{"http://example.test", "https://example.test"} {
		r := httptest.NewRequest(http.MethodPost, address, nil)
		c := sessionCookie(r, "fixture", expiry, 86400)
		if c.Name != "session" || c.Path != "/" || !c.HttpOnly || c.Secure != (r.TLS != nil) ||
			c.SameSite != http.SameSiteLaxMode || !c.Expires.Equal(expiry) || c.MaxAge != 86400 {
			t.Fatalf("некорректные свойства cookie для %s", address)
		}
	}
}
