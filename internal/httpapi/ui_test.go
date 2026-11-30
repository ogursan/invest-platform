package httpapi

import (
	"mime"
	"net/http"
	"strings"
	"testing"
)

func TestCabinetPublicResources(t *testing.T) {
	h, store := testHandler(t)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path, mediaType string
	}{
		{"/", "text/html"},
		{"/assets/cabinet.js", "text/javascript"},
		{"/assets/cabinet.css", "text/css"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			// The shell and assets do not depend on authentication or database availability.
			w := request(h, http.MethodGet, tc.path, "", "")
			if w.Code != http.StatusOK || w.Body.Len() == 0 {
				t.Fatalf("public resource: %d %s", w.Code, w.Body.String())
			}
			mediaType, _, err := mime.ParseMediaType(w.Header().Get("Content-Type"))
			if err != nil || mediaType != tc.mediaType {
				t.Fatalf("Content-Type = %q, err = %v", w.Header().Get("Content-Type"), err)
			}
			if tc.path == "/" {
				for _, asset := range []string{"/assets/cabinet.js", "/assets/cabinet.css"} {
					if !strings.Contains(w.Body.String(), asset) {
						t.Errorf("HTML does not reference %s", asset)
					}
				}
			}
		})
	}
}

func TestCabinetDoesNotBroadenPublicRouting(t *testing.T) {
	h, _ := testHandler(t)
	for _, path := range []string{
		"/assets/", "/assets/unknown.js", "/assets/cabinet.js/private",
		"/assets/../api/me", "/assets/../api/users", "/assets/cabinet.css/",
		"//", "/unknown", "/api/me", "/api/problems", "/api/pools", "/api/events",
	} {
		t.Run(path, func(t *testing.T) {
			assertError(t, request(h, http.MethodGet, path, "", ""), http.StatusUnauthorized, "unauthenticated")
		})
	}
	for _, path := range []string{"/assets/", "/assets/unknown.js", "/assets/cabinet.js/private", "/unknown"} {
		assertError(t, request(h, http.MethodGet, path, "region-1", "region"), http.StatusNotFound, "not_found")
	}
	for _, path := range []string{"/", "/assets/cabinet.js", "/assets/cabinet.css"} {
		for _, method := range []string{http.MethodHead, http.MethodPost} {
			assertError(t, request(h, method, path, "", ""), http.StatusUnauthorized, "unauthenticated")
			w := request(h, method, path, "region-1", "region")
			assertError(t, w, http.StatusMethodNotAllowed, "method_not_allowed")
			if w.Header().Get("Allow") != http.MethodGet {
				t.Fatalf("%s %s Allow = %q", method, path, w.Header().Get("Allow"))
			}
		}
	}
}
