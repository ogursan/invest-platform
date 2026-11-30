package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ogursan/invest-platform/internal/storage"
)

func testHandler(t *testing.T) (http.Handler, *storage.Store) {
	t.Helper()
	store, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "api.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return New(store), store
}

func request(h http.Handler, method, path, id, role string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	if id != "" {
		r.Header.Set("X-User-Id", id)
	}
	if role != "" {
		r.Header.Set("X-Role", role)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestPublicAndAuthenticatedEndpoints(t *testing.T) {
	h, _ := testHandler(t)
	w := request(h, "GET", "/healthz", "", "")
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"status":"ok"}` {
		t.Fatalf("healthz: %d %s", w.Code, w.Body.String())
	}
	w = request(h, "GET", "/api/users", "", "")
	var result struct {
		Items []storage.User `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || len(result.Items) != 7 {
		t.Fatalf("selector: %d %s, %v", w.Code, w.Body.String(), err)
	}
	for _, user := range result.Items {
		t.Run(user.ID, func(t *testing.T) {
			w := request(h, "GET", "/api/me?user_id=expert-1", user.ID, user.Role)
			var got storage.User
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != 200 || got != user {
				t.Fatalf("identity: %d %s, %v", w.Code, w.Body.String(), err)
			}
			var fields map[string]any
			if err := json.Unmarshal(w.Body.Bytes(), &fields); err != nil || len(fields) != 3 {
				t.Fatalf("identity fields: %v, %v", fields, err)
			}
		})
	}
}

func TestAuthenticationAndRoutingErrors(t *testing.T) {
	h, _ := testHandler(t)
	for _, tc := range []struct {
		name, method, path, id, role string
		status                       int
		code                         string
	}{
		{"no headers", "GET", "/api/me", "", "", 401, "unauthenticated"},
		{"query bypass", "GET", "/api/me?user_id=region-1&role=region", "", "", 401, "unauthenticated"},
		{"no role", "GET", "/api/me", "region-1", "", 401, "unauthenticated"},
		{"no id", "GET", "/api/me", "", "region", 401, "unauthenticated"},
		{"unknown user", "GET", "/api/me", "unknown", "region", 401, "unauthenticated"},
		{"SQL injection", "GET", "/api/me", "region-1' OR 1=1 --", "region", 401, "unauthenticated"},
		{"role mismatch", "GET", "/api/me", "region-1", "expert", 403, "role_mismatch"},
		{"role case mismatch", "GET", "/api/me", "region-1", "Region", 403, "role_mismatch"},
		{"unknown requires auth", "GET", "/api/unknown", "", "", 401, "unauthenticated"},
		{"unknown authenticated", "GET", "/api/unknown", "region-1", "region", 404, "not_found"},
		{"method requires auth", "POST", "/api/me", "", "", 401, "unauthenticated"},
		{"public method requires auth", "POST", "/api/users", "", "", 401, "unauthenticated"},
		{"method rejected", "POST", "/api/me", "region-1", "region", 405, "method_not_allowed"},
		{"head rejected", "HEAD", "/api/me", "region-1", "region", 405, "method_not_allowed"},
		{"root not implemented", "GET", "/", "", "", 404, "not_found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := request(h, tc.method, tc.path, tc.id, tc.role)
			assertError(t, w, tc.status, tc.code)
			if tc.status == 405 && w.Header().Get("Allow") != "GET" {
				t.Fatalf("Allow = %q", w.Header().Get("Allow"))
			}
		})
	}
}

func TestDatabaseUnavailable(t *testing.T) {
	h, store := testHandler(t)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/healthz", "/api/users", "/api/me"} {
		w := request(h, "GET", path, "region-1", "region")
		assertError(t, w, 503, "temporarily_unavailable")
		if strings.Contains(w.Body.String(), "sql") {
			t.Fatal("database details leaked")
		}
	}
}

func assertError(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	var body struct {
		Error struct{ Code, Message string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || w.Code != status || body.Error.Code != code || body.Error.Message == "" {
		t.Fatalf("want %d/%s, got %d %s, decode=%v", status, code, w.Code, w.Body.String(), err)
	}
	if w.Header().Get("Content-Type") != "application/json; charset=utf-8" {
		t.Fatalf("Content-Type = %q", w.Header().Get("Content-Type"))
	}
}
