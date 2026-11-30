package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ogursan/invest-platform/internal/events"
	"github.com/ogursan/invest-platform/internal/storage"
)

func bodyRequest(h http.Handler, method, path, id, role, body, contentType string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("X-User-Id", id)
	r.Header.Set("X-Role", role)
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func createJSON[T any](t *testing.T, h http.Handler, path, id, role, body string) T {
	t.Helper()
	w := bodyRequest(h, "POST", path, id, role, body, "application/json; charset=utf-8")
	var result T
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 201 {
		t.Fatalf("POST %s: %d %s %v", path, w.Code, w.Body.String(), err)
	}
	return result
}

func listJSON[T any](t *testing.T, h http.Handler, path, id, role string) []T {
	t.Helper()
	w := request(h, "GET", path, id, role)
	var result struct {
		Items []T `json:"items"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || result.Items == nil {
		t.Fatalf("GET %s: %d %s %v", path, w.Code, w.Body.String(), err)
	}
	return result.Items
}

const validDescription = `{"title":"  Очистка воды  ","description":"  Региональная проблема  "}`

func TestMatchingHTTPAndAuditVisibility(t *testing.T) {
	h, s := testHandler(t)
	p := createJSON[storage.Problem](t, h, "/api/problems?user_id=region-2", "region-1", "region", validDescription)
	other := createJSON[storage.Problem](t, h, "/api/problems", "region-2", "region", validDescription)
	if p.RegionID != "region-1" || p.Title != "Очистка воды" || p.Description != "Региональная проблема" || p.MatchID != nil || p.Status != "published" {
		t.Fatalf("problem=%+v", p)
	}
	if _, err := time.Parse(time.RFC3339Nano, p.CreatedAt); err != nil || len(p.CreatedAt) != 30 {
		t.Fatalf("timestamp=%s %v", p.CreatedAt, err)
	}
	path := "/api/problems/" + p.ID
	a := createJSON[storage.Solution](t, h, path+"/solutions?user_id=technologist-2", "technologist-1", "technologist", validDescription)
	b := createJSON[storage.Solution](t, h, path+"/solutions", "technologist-2", "technologist", validDescription)
	if a.TechnologistID != "technologist-1" || a.ProblemID != p.ID || a.Status != "proposed" {
		t.Fatalf("solution=%+v", a)
	}
	for _, tc := range []struct {
		id, role            string
		problems, solutions int
	}{
		{"region-1", "region", 1, 2}, {"region-2", "region", 1, -1},
		{"technologist-1", "technologist", 2, 1}, {"technologist-2", "technologist", 2, 1}, {"expert-1", "expert", 2, 2},
	} {
		if got := listJSON[storage.Problem](t, h, "/api/problems?user_id=region-1", tc.id, tc.role); len(got) != tc.problems {
			t.Fatalf("%s problems=%+v", tc.id, got)
		}
		if tc.solutions < 0 {
			assertError(t, request(h, "GET", path, tc.id, tc.role), 404, "not_found")
			assertError(t, request(h, "GET", path+"/solutions", tc.id, tc.role), 404, "not_found")
		} else if got := listJSON[storage.Solution](t, h, path+"/solutions?user_id=expert-1", tc.id, tc.role); len(got) != tc.solutions {
			t.Fatalf("%s solutions=%+v", tc.id, got)
		} else if tc.role == "technologist" && got[0].TechnologistID != tc.id {
			t.Fatalf("foreign solution leaked: %+v", got)
		}
	}
	wrong := createJSON[storage.Solution](t, h, "/api/problems/"+other.ID+"/solutions", "technologist-1", "technologist", validDescription)
	assertError(t, bodyRequest(h, "POST", path+"/matches", "expert-1", "expert", `{"solution_id":"`+wrong.ID+`"}`, "application/json"), 409, "solution_problem_mismatch")
	assertError(t, bodyRequest(h, "POST", path+"/matches", "expert-1", "expert", `{"solution_id":"missing"}`, "application/json"), 404, "not_found")
	m := createJSON[storage.Match](t, h, path+"/matches", "expert-1", "expert", `{"solution_id":"`+a.ID+`"}`)
	if m.ProblemID != p.ID || m.SolutionID != a.ID || m.ExpertID != "expert-1" || m.Status != "confirmed" {
		t.Fatalf("match=%+v", m)
	}
	assertError(t, bodyRequest(h, "POST", path+"/matches", "expert-1", "expert", `{"solution_id":"`+b.ID+`"}`, "application/json"), 409, "problem_already_matched")
	assertError(t, bodyRequest(h, "POST", path+"/solutions", "technologist-1", "technologist", validDescription, "application/json"), 409, "problem_already_matched")
	if items := listJSON[events.Event](t, h, "/api/events", "expert-1", "expert"); len(items) != 0 {
		t.Fatalf("HTTP published synchronously: %+v", items)
	}
	bus := &events.Bus{}
	bus.Subscribe(s.RecordAudit)
	d := events.Dispatcher{Outbox: s, Bus: bus}
	if err := d.DispatchOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, role        string
		count, filtered int
	}{
		{"region-1", "region", 2, 2}, {"region-2", "region", 1, -1},
		{"technologist-1", "technologist", 3, 2}, {"technologist-2", "technologist", 2, 1},
		{"expert-1", "expert", 3, 2}, {"investor-1", "investor", 0, -1}, {"investor-2", "investor", 0, -1},
	} {
		items := listJSON[events.Event](t, h, "/api/events?user_id=expert-1", tc.id, tc.role)
		if len(items) != tc.count {
			t.Fatalf("%s events=%+v", tc.id, items)
		}
		filter := "/api/events?problem_id=" + p.ID
		if tc.filtered < 0 {
			assertError(t, request(h, "GET", filter, tc.id, tc.role), 404, "not_found")
		} else if got := listJSON[events.Event](t, h, filter, tc.id, tc.role); len(got) != tc.filtered {
			t.Fatalf("%s filtered=%+v", tc.id, got)
		}
		for _, filter := range []string{"?problem_id=unknown", "?pool_id=unknown", "?pool_id=" + p.ID} {
			assertError(t, request(h, "GET", "/api/events"+filter, tc.id, tc.role), 404, "not_found")
		}
	}
	items := listJSON[events.Event](t, h, "/api/events?problem_id="+p.ID, "expert-1", "expert")
	for _, item := range items {
		if item.ID == "" || item.Version != 1 || item.PoolID != nil || item.ProblemID != p.ID {
			t.Fatalf("envelope=%+v", item)
		}
		var payload map[string]string
		if err := json.Unmarshal(item.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		switch item.Name {
		case "ProblemPublished":
			if len(payload) != 4 || payload["title"] != p.Title || payload["description"] != p.Description || payload["region_id"] != p.RegionID || payload["problem_id"] != p.ID || item.ActorID != p.RegionID {
				t.Fatalf("published payload=%+v", payload)
			}
		case "SolutionMatched":
			if len(payload) != 5 || payload["match_id"] != m.ID || payload["solution_id"] != a.ID || payload["technologist_id"] != a.TechnologistID || payload["expert_id"] != m.ExpertID || payload["problem_id"] != p.ID || item.ActorID != m.ExpertID {
				t.Fatalf("matched payload=%+v", payload)
			}
		default:
			t.Fatalf("unexpected event=%+v", item)
		}
	}
}

func TestMatchingHTTPRoleAndMethodMatrix(t *testing.T) {
	h, _ := testHandler(t)
	p := createJSON[storage.Problem](t, h, "/api/problems", "region-1", "region", validDescription)
	path := "/api/problems/" + p.ID
	solution := createJSON[storage.Solution](t, h, path+"/solutions", "technologist-1", "technologist", validDescription)
	for _, role := range []string{"region", "technologist", "expert", "investor"} {
		for _, tc := range []struct{ path, allowed, body string }{
			{"/api/problems", "region", validDescription}, {path + "/solutions", "technologist", validDescription}, {path + "/matches", "expert", `{"solution_id":"` + solution.ID + `"}`},
		} {
			if role == tc.allowed {
				continue
			}
			// Role rejection precedes missing media type, malformed/oversize input and unknown object.
			assertError(t, bodyRequest(h, "POST", tc.path, role+"-1", role, "invalid", ""), 403, "forbidden")
			assertError(t, bodyRequest(h, "POST", tc.path, role+"-1", role, strings.Repeat("x", 65537), "application/json"), 403, "forbidden")
		}
	}
	for _, path := range []string{"/api/problems", path, path + "/solutions"} {
		assertError(t, request(h, "GET", path, "investor-1", "investor"), 403, "forbidden")
	}
	for _, tc := range []struct{ path, allow string }{
		{"/api/problems", "GET, POST"}, {path, "GET"}, {path + "/solutions", "GET, POST"}, {path + "/matches", "POST"}, {"/api/events", "GET"},
	} {
		w := request(h, "DELETE", tc.path, "expert-1", "expert")
		assertError(t, w, 405, "method_not_allowed")
		if w.Header().Get("Allow") != tc.allow {
			t.Fatalf("allow=%q", w.Header().Get("Allow"))
		}
		assertError(t, request(h, "GET", tc.path, "", ""), 401, "unauthenticated")
	}
	assertError(t, bodyRequest(h, "POST", "/api/problems", "region-1", "expert", "invalid", ""), 403, "role_mismatch")
}

func TestJSONValidationAndBoundaries(t *testing.T) {
	h, _ := testHandler(t)
	for _, tc := range []struct {
		name, body, contentType string
		status                  int
		code                    string
	}{
		{"missing media", validDescription, "", 415, "unsupported_media_type"},
		{"wrong media", validDescription, "text/plain", 415, "unsupported_media_type"},
		{"empty", "", "application/json", 400, "invalid_json"},
		{"syntax", "{", "application/json", 400, "invalid_json"},
		{"top null", "null", "application/json", 400, "invalid_json"},
		{"array", "[]", "application/json", 400, "invalid_json"},
		{"multiple", validDescription + ` {}`, "application/json", 400, "invalid_json"},
		{"unknown", `{"title":"x","description":"y","region_id":"region-2"}`, "application/json", 400, "invalid_json"},
		{"number", `{"title":1,"description":"y"}`, "application/json", 400, "invalid_json"},
		{"object", `{"title":{},"description":"y"}`, "application/json", 400, "invalid_json"},
		{"missing", `{"title":"x"}`, "application/json", 400, "validation_error"},
		{"null", `{"title":null,"description":"y"}`, "application/json", 400, "validation_error"},
		{"empty field", `{"title":"　 \t ","description":"y"}`, "application/json", 400, "validation_error"},
		{"long title", `{"title":"` + strings.Repeat("я", 201) + `","description":"y"}`, "application/json", 400, "validation_error"},
		{"long description", `{"title":"x","description":"` + strings.Repeat("я", 4001) + `"}`, "application/json", 400, "validation_error"},
		{"too large", validDescription + strings.Repeat(" ", 65537-len(validDescription)), "application/json", 413, "body_too_large"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertError(t, bodyRequest(h, "POST", "/api/problems", "region-1", "region", tc.body, tc.contentType), tc.status, tc.code)
		})
	}
	for _, body := range []string{
		`{"title":"я","description":"🦊"}`,
		`{"title":"  ` + strings.Repeat("я", 200) + `  ","description":"` + strings.Repeat("🦊", 4000) + `"}`,
		validDescription + strings.Repeat(" ", 65536-len(validDescription)),
	} {
		createJSON[storage.Problem](t, h, "/api/problems", "region-1", "region", body)
	}
	for _, tc := range []struct{ body, code string }{
		{`{}`, "validation_error"}, {`{"solution_id":null}`, "validation_error"}, {`{"solution_id":"  "}`, "validation_error"}, {`{"solution_id":123}`, "invalid_json"}, {`{"solution_id":"x","expert_id":"expert-1"}`, "invalid_json"},
	} {
		assertError(t, bodyRequest(h, "POST", "/api/problems/unknown/matches", "expert-1", "expert", tc.body, "application/json"), 400, tc.code)
	}
	assertError(t, bodyRequest(h, "POST", "/api/problems/unknown/solutions", "technologist-1", "technologist", "{", "application/json"), 400, "invalid_json")
	assertError(t, bodyRequest(h, "POST", "/api/problems/unknown/solutions", "technologist-1", "technologist", validDescription, "application/json"), 404, "not_found")
}
