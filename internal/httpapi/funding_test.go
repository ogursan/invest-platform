package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/ogursan/invest-platform/internal/events"
	"github.com/ogursan/invest-platform/internal/storage"
)

func fundingRequest(h http.Handler, path, id, role, body, key string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("X-User-Id", id)
	r.Header.Set("X-Role", role)
	r.Header.Set("Content-Type", "application/json")
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func httpPool(t *testing.T, h http.Handler, target, regionID, techID string) map[string]string {
	t.Helper()
	p := createJSON[storage.Problem](t, h, "/api/problems", regionID, "region", validDescription)
	s := createJSON[storage.Solution](t, h, "/api/problems/"+p.ID+"/solutions", techID, "technologist", validDescription)
	otherTech := "technologist-2"
	if techID == otherTech {
		otherTech = "technologist-1"
	}
	createJSON[storage.Solution](t, h, "/api/problems/"+p.ID+"/solutions", otherTech, "technologist", validDescription)
	m := createJSON[storage.Match](t, h, "/api/problems/"+p.ID+"/matches", "expert-1", "expert", `{"solution_id":"`+s.ID+`"}`)
	return createJSON[map[string]string](t, h, "/api/pools?user_id=region-2", regionID, "region", `{"match_id":"`+m.ID+`","target_amount":"`+target+`"}`)
}

func responseObject(t *testing.T, w *httptest.ResponseRecorder, status int) map[string]string {
	t.Helper()
	var result map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != status {
		t.Fatalf("response=%d %s err=%v", w.Code, w.Body.String(), err)
	}
	return result
}

func assertFields(t *testing.T, value map[string]string, fields string) {
	t.Helper()
	want := strings.Fields(fields)
	got := make([]string, 0, len(value))
	for key := range value {
		got = append(got, key)
	}
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("fields=%v want=%v value=%v", got, want, value)
	}
}

const investorPoolFields = "id problem_title solution_title target_amount funded_amount status created_at"
const ownerPoolFields = investorPoolFields + " match_id problem_id solution_id region_id total_profit_amount"
const investmentFields = "id pool_id investor_id amount status created_at"

func TestFundingHTTPProjectionsAndAudit(t *testing.T) {
	h, s := testHandler(t)
	p := httpPool(t, h, "1000000", "region-1", "technologist-1")
	path := "/api/pools/" + p["id"]
	assertFields(t, p, ownerPoolFields)
	if p["funded_amount"] != "0" || p["total_profit_amount"] != "0" || p["status"] != "open" || p["region_id"] != "region-1" {
		t.Fatalf("pool=%v", p)
	}
	// A proposal on the same problem does not grant access to the selected pool.
	for _, tc := range []struct {
		id, role string
		visible  bool
		fields   string
	}{
		{"region-1", "region", true, ownerPoolFields}, {"region-2", "region", false, ""},
		{"expert-1", "expert", true, ownerPoolFields}, {"technologist-1", "technologist", true, ownerPoolFields}, {"technologist-2", "technologist", false, ""},
		{"investor-1", "investor", true, investorPoolFields}, {"investor-2", "investor", true, investorPoolFields},
	} {
		items := listJSON[map[string]string](t, h, "/api/pools?user_id=expert-1", tc.id, tc.role)
		w := request(h, "GET", path, tc.id, tc.role)
		if !tc.visible {
			if len(items) != 0 {
				t.Fatalf("hidden pool=%v", items)
			}
			assertError(t, w, 404, "not_found")
			continue
		}
		if len(items) != 1 {
			t.Fatalf("pool count=%v", items)
		}
		assertFields(t, items[0], tc.fields)
		assertFields(t, responseObject(t, w, 200), tc.fields)
	}
	if got := listJSON[map[string]string](t, h, path+"/investments", "investor-1", "investor"); len(got) != 0 {
		t.Fatalf("initial investments=%v", got)
	}
	if got := listJSON[events.Event](t, h, "/api/events?problem_id="+p["problem_id"], "investor-1", "investor"); len(got) != 0 {
		t.Fatal(got)
	}
	assertError(t, request(h, "GET", "/api/problems/"+p["problem_id"], "investor-1", "investor"), 403, "forbidden")
	a := responseObject(t, fundingRequest(h, path+"/investments?user_id=investor-2", "investor-1", "investor", `{"amount":"600000"}`, "one"), 201)
	assertFields(t, a, investmentFields)
	if a["investor_id"] != "investor-1" || a["amount"] != "600000" || a["status"] != "accepted" {
		t.Fatal(a)
	}
	card := responseObject(t, request(h, "GET", path, "investor-1", "investor"), 200)
	assertFields(t, card, investorPoolFields+" my_invested_amount my_payout_amount")
	if card["my_invested_amount"] != "600000" || card["my_payout_amount"] != "0" {
		t.Fatal(card)
	}
	assertFields(t, responseObject(t, request(h, "GET", path, "investor-2", "investor"), 200), investorPoolFields)
	assertError(t, fundingRequest(h, path+"/investments", "investor-2", "investor", `{"amount":"400001"}`, "over"), 409, "pool_target_exceeded")
	b := responseObject(t, fundingRequest(h, path+"/investments", "investor-2", "investor", `{"amount":"400000"}`, "over"), 201)
	for _, tc := range []struct {
		id, role string
		count    int
	}{
		{"region-1", "region", 2}, {"expert-1", "expert", 2}, {"investor-1", "investor", 1}, {"investor-2", "investor", 1},
	} {
		items := listJSON[map[string]string](t, h, path+"/investments?user_id=expert-1", tc.id, tc.role)
		if len(items) != tc.count {
			t.Fatalf("%s investments=%v", tc.id, items)
		}
		for _, item := range items {
			assertFields(t, item, investmentFields)
			if tc.role == "investor" && item["investor_id"] != tc.id {
				t.Fatalf("foreign investment=%v", item)
			}
		}
	}
	assertError(t, request(h, "GET", path+"/investments", "technologist-1", "technologist"), 403, "forbidden")
	assertError(t, request(h, "GET", path+"/investments", "region-2", "region"), 404, "not_found")
	for _, tc := range []struct {
		id, key, amount string
		original        map[string]string
	}{{"investor-1", "one", "600000", a}, {"investor-2", "over", "400000", b}} {
		got := responseObject(t, fundingRequest(h, path+"/investments", tc.id, "investor", `{"amount":"`+tc.amount+`"}`, tc.key), 200)
		if !reflect.DeepEqual(got, tc.original) {
			t.Fatalf("replay changed response=%v original=%v", got, tc.original)
		}
		assertError(t, fundingRequest(h, path+"/investments", tc.id, "investor", `{"amount":"1"}`, tc.key), 409, "idempotency_conflict")
		assertError(t, fundingRequest(h, path+"/investments", tc.id, "investor", `{"amount":"1"}`, "new"), 409, "pool_closed")
	}
	bus := &events.Bus{}
	bus.Subscribe(s.RecordAudit)
	d := events.Dispatcher{Outbox: s, Bus: bus}
	if err := d.DispatchOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, role           string
		all, problem, pool int
	}{
		{"region-1", "region", 4, 4, 2}, {"region-2", "region", 0, -1, -1},
		{"expert-1", "expert", 4, 4, 2}, {"technologist-1", "technologist", 2, 2, 0}, {"technologist-2", "technologist", 1, 1, -1},
		{"investor-1", "investor", 1, 1, 1}, {"investor-2", "investor", 1, 1, 1},
	} {
		for _, filter := range []struct {
			query string
			count int
		}{{"", tc.all}, {"?problem_id=" + p["problem_id"], tc.problem}, {"?pool_id=" + p["id"], tc.pool}, {"?problem_id=" + p["problem_id"] + "&pool_id=" + p["id"], tc.pool}} {
			if filter.count < 0 {
				assertError(t, request(h, "GET", "/api/events"+filter.query, tc.id, tc.role), 404, "not_found")
				continue
			}
			items := listJSON[events.Event](t, h, "/api/events"+filter.query, tc.id, tc.role)
			if len(items) != filter.count {
				t.Fatalf("%s %s events=%+v want=%d", tc.id, filter.query, items, filter.count)
			}
			for _, e := range items {
				if tc.role == "investor" && (e.ActorID != tc.id || e.Name != "InvestmentAccepted") {
					t.Fatalf("audit leak=%+v", e)
				}
			}
		}
	}
	other := httpPool(t, h, "5", "region-2", "technologist-2")
	for _, id := range []string{"expert-1", "investor-1"} {
		role := strings.Split(id, "-")[0]
		if items := listJSON[events.Event](t, h, "/api/events?problem_id="+p["problem_id"]+"&pool_id="+other["id"], id, role); len(items) != 0 {
			t.Fatalf("intersection=%v", items)
		}
	}
	assertError(t, request(h, "GET", "/api/events?problem_id="+other["problem_id"]+"&pool_id="+p["id"], "region-1", "region"), 404, "not_found")
}

func TestClosedPoolHiddenFromNonparticipant(t *testing.T) {
	h, s := testHandler(t)
	p := httpPool(t, h, "1", "region-1", "technologist-1")
	path := "/api/pools/" + p["id"]
	responseObject(t, fundingRequest(h, path+"/investments", "investor-1", "investor", `{"amount":"1"}`, "one"), 201)
	bus := &events.Bus{}
	bus.Subscribe(s.RecordAudit)
	d := events.Dispatcher{Outbox: s, Bus: bus}
	if err := d.DispatchOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{path, path + "/investments", "/api/events?pool_id=" + p["id"], "/api/events?problem_id=" + p["problem_id"]} {
		assertError(t, request(h, "GET", path, "investor-2", "investor"), 404, "not_found")
	}
	for _, path := range []string{"/api/pools", "/api/events"} {
		if items := listJSON[map[string]any](t, h, path, "investor-2", "investor"); len(items) != 0 {
			t.Fatalf("hidden list=%v", items)
		}
	}
	assertError(t, fundingRequest(h, path+"/investments", "investor-2", "investor", `{"amount":"1"}`, "one"), 404, "not_found")
}

func TestFundingHTTPValidation(t *testing.T) {
	h, _ := testHandler(t)
	for _, endpoint := range []struct{ path, id, role, prefix, field string }{
		{"/api/pools", "region-1", "region", `"match_id":"unknown",`, "target_amount"},
		{"/api/pools/unknown/investments", "investor-1", "investor", "", "amount"},
		{"/api/pools/unknown/profits", "region-1", "region", "", "amount"},
	} {
		for _, raw := range []string{`null`, `0`, `1`, `1.0`, `1e1`, `true`, `[]`, `{}`, `""`, `"0"`, `"00"`, `"01"`, `"+1"`, `"-1"`, `" 1"`, `"1 "`, `"1.0"`, `"1e3"`, `"１２"`, `"١"`, `"9223372036854775808"`} {
			body := "{" + endpoint.prefix + `"` + endpoint.field + `":` + raw + "}"
			assertError(t, fundingRequest(h, endpoint.path, endpoint.id, endpoint.role, body, "valid"), 400, "invalid_amount")
		}
		missing := "{}"
		if endpoint.prefix != "" {
			missing = `{"match_id":"unknown"}`
		}
		assertError(t, fundingRequest(h, endpoint.path, endpoint.id, endpoint.role, missing, "valid"), 400, "invalid_amount")
		valid := "{" + endpoint.prefix + `"` + endpoint.field + `":"1"}`
		for _, body := range []string{"", "{", "null", "[]", `1`, `"x"`, valid + " {}", strings.TrimSuffix(valid, "}") + `,"investor_id":"investor-2"}`} {
			assertError(t, fundingRequest(h, endpoint.path, endpoint.id, endpoint.role, body, "valid"), 400, "invalid_json")
		}
		assertError(t, fundingRequest(h, endpoint.path, endpoint.id, endpoint.role, valid+strings.Repeat(" ", 65537-len(valid)), "valid"), 413, "body_too_large")
		assertError(t, fundingRequest(h, endpoint.path, endpoint.id, endpoint.role, valid+strings.Repeat(" ", 65536-len(valid)), "valid"), 404, "not_found")
		assertError(t, bodyRequest(h, "POST", endpoint.path, endpoint.id, endpoint.role, valid, "text/plain"), 415, "unsupported_media_type")
		assertError(t, fundingRequest(h, endpoint.path, "", "", "{", "valid"), 401, "unauthenticated")
	}
	for _, tc := range []struct{ value, code string }{{"", "validation_error"}, {`null`, "validation_error"}, {`" "`, "validation_error"}, {`1`, "invalid_json"}, {`{}`, "invalid_json"}} {
		body := `{"target_amount":"1"}`
		if tc.value != "" {
			body = `{"target_amount":"1","match_id":` + tc.value + `}`
		}
		assertError(t, fundingRequest(h, "/api/pools", "region-1", "region", body, ""), 400, tc.code)
	}
	assertError(t, fundingRequest(h, "/api/pools/unknown/investments", "investor-1", "investor", `{"amount":"1"}`, ""), 400, "idempotency_key_required")
	for _, key := range []string{" ", " leading", "trailing ", "a/b", "a,b", "кириллица", strings.Repeat("a", 129)} {
		assertError(t, fundingRequest(h, "/api/pools/unknown/investments", "investor-1", "investor", `{"amount":"1"}`, key), 400, "invalid_idempotency_key")
	}
	for _, key := range []string{"a", "AZaz09._:-", strings.Repeat("A", 128)} {
		assertError(t, fundingRequest(h, "/api/pools/unknown/investments", "investor-1", "investor", `{"amount":"1"}`, key), 404, "not_found")
	}
}

func TestFundingHTTPRolesMethodsAndMaximum(t *testing.T) {
	h, _ := testHandler(t)
	for _, role := range []string{"region", "technologist", "expert", "investor"} {
		for _, endpoint := range []struct{ path, allowed string }{{"/api/pools", "region"}, {"/api/pools/unknown/investments", "investor"}, {"/api/pools/unknown/profits", "region"}} {
			if role != endpoint.allowed {
				assertError(t, fundingRequest(h, endpoint.path, role+"-1", role, "{", ""), 403, "forbidden")
			}
		}
	}
	for _, tc := range []struct{ path, allow string }{{"/api/pools", "GET, POST"}, {"/api/pools/unknown", "GET"}, {"/api/pools/unknown/investments", "GET, POST"}, {"/api/pools/unknown/profits", "POST"}, {"/api/pools/unknown/distributions", "GET"}} {
		w := request(h, "DELETE", tc.path, "expert-1", "expert")
		assertError(t, w, 405, "method_not_allowed")
		if w.Header().Get("Allow") != tc.allow {
			t.Fatalf("Allow=%s", w.Header().Get("Allow"))
		}
	}
	p := httpPool(t, h, "9223372036854775807", "region-1", "technologist-1")
	path := "/api/pools/" + p["id"]
	if p["target_amount"] != "9223372036854775807" {
		t.Fatal(p)
	}
	body := `{"match_id":"` + p["match_id"] + `","target_amount":"1"}`
	assertError(t, fundingRequest(h, "/api/pools", "region-1", "region", body, ""), 409, "pool_already_exists")
	assertError(t, fundingRequest(h, "/api/pools", "region-2", "region", body, ""), 404, "not_found")
	i := responseObject(t, fundingRequest(h, path+"/investments", "investor-1", "investor", `{"amount":"9223372036854775807"}`, "maximum"), 201)
	if i["amount"] != "9223372036854775807" {
		t.Fatal(i)
	}
	card := responseObject(t, request(h, "GET", path, "investor-1", "investor"), 200)
	if card["funded_amount"] != i["amount"] || card["my_invested_amount"] != i["amount"] || card["status"] != "funded" {
		t.Fatal(card)
	}
}
