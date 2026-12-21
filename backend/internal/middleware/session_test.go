package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"smart-tiered-storage/backend/internal/auth"
	"smart-tiered-storage/backend/internal/model"
)

type testProfiles struct{ role string }

func (p *testProfiles) Profile(_ context.Context, id string) (model.Profile, error) {
	return model.Profile{UserID: id, Role: p.role}, nil
}

func TestAdminReadsCurrentRole(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000001"
	tokens := auth.NewSession("fixture session signing secret only for testing")
	token, err := tokens.Issue(id, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	profiles := &testProfiles{}
	handler := Session(tokens, profiles)(Admin(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})))
	for _, test := range []struct {
		role   string
		status int
	}{
		{"user", http.StatusForbidden}, {"admin", http.StatusNoContent}, {"user", http.StatusForbidden},
	} {
		profiles.role = test.role
		r := httptest.NewRequest(http.MethodGet, "/api/v1/admin/test", nil)
		r.AddCookie(&http.Cookie{Name: CookieName, Value: token})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != test.status {
			t.Fatalf("роль %s: статус %d вместо %d", test.role, w.Code, test.status)
		}
	}
}
