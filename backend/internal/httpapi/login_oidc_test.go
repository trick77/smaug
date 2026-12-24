package httpapi_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/trick77/smaug/internal/httpapi"
)

// A server without a provider should look like it has no such endpoint, not like it has a broken one.
func TestOIDCRoutesAre404WhenSignInIsNotConfigured(t *testing.T) {
	h := httpapi.NewLoginHandler("token", nil, 0)
	for _, path := range []string{"/auth/login", "/auth/callback?code=x&state=y"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s: status = %d, want 404", path, rec.Code)
		}
	}
}
