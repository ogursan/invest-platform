package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbeddedCabinet(t *testing.T) {
	handler := New()
	for _, tc := range []struct{ path, contentType, contains string }{
		{"/", "text/html", `id="user-select"`},
		{"/assets/cabinet.js", "text/javascript", "Idempotency-Key"},
		{"/assets/cabinet.css", "text/css", "@media"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Type"), tc.contentType) || !strings.Contains(w.Body.String(), tc.contains) {
				t.Fatalf("unexpected asset response: %d %v", w.Code, w.Header())
			}
			if w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "object-src 'none'") {
				t.Fatal("missing security headers")
			}
		})
	}
}

func TestCabinetExactRoutesAndMethods(t *testing.T) {
	handler := New()
	for _, path := range []string{"/missing", "/assets/", "/assets/index.html", "/assets/../ui.go"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusNotFound {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	for _, path := range []string{"/", "/assets/cabinet.js", "/assets/cabinet.css"} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, nil))
		if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET" {
			t.Errorf("POST %s: %d %v", path, w.Code, w.Header())
		}
	}
}
