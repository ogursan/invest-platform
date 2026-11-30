package httpapi

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/ogursan/invest-platform/internal/events"
)

func rawObject(t *testing.T, w *httptest.ResponseRecorder, status int) map[string]json.RawMessage {
	t.Helper()
	var result map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != status {
		t.Fatalf("response=%d %s err=%v", w.Code, w.Body.String(), err)
	}
	return result
}

func rawFields(t *testing.T, value map[string]json.RawMessage, fields string) {
	t.Helper()
	keys := make(map[string]string, len(value))
	for key := range value {
		keys[key] = ""
	}
	assertFields(t, keys, fields)
}

func TestProfitHTTPProjectionsAndAudit(t *testing.T) {
	h, s := testHandler(t)
	p := httpPool(t, h, "1000000", "region-1", "technologist-1")
	path := "/api/pools/" + p["id"]
	if items := listJSON[map[string]string](t, h, path+"/distributions", "investor-1", "investor"); len(items) != 0 {
		t.Fatal(items)
	}
	assertError(t, fundingRequest(h, path+"/profits", "region-1", "region", `{"amount":"100000"}`, "profit"), 409, "pool_not_funded")
	responseObject(t, fundingRequest(h, path+"/investments", "investor-1", "investor", `{"amount":"200000"}`, "a"), 201)
	responseObject(t, fundingRequest(h, path+"/investments", "investor-1", "investor", `{"amount":"400000"}`, "b"), 201)
	responseObject(t, fundingRequest(h, path+"/investments", "investor-2", "investor", `{"amount":"400000"}`, "a"), 201)
	w := fundingRequest(h, path+"/profits?user_id=region-2", "region-1", "region", `{"amount":"100000"}`, "profit")
	d := rawObject(t, w, 201)
	rawFields(t, d, "id pool_id profit_amount total_invested status created_at payouts")
	if string(d["profit_amount"]) != `"100000"` || string(d["total_invested"]) != `"1000000"` || string(d["status"]) != `"completed"` {
		t.Fatal(d)
	}
	var payouts []map[string]string
	if err := json.Unmarshal(d["payouts"], &payouts); err != nil {
		t.Fatal(err)
	}
	want := []map[string]string{{"investor_id": "investor-1", "invested_amount": "600000", "amount": "60000"}, {"investor_id": "investor-2", "invested_amount": "400000", "amount": "40000"}}
	if !reflect.DeepEqual(payouts, want) {
		t.Fatal(payouts)
	}
	replay := fundingRequest(h, path+"/profits", "region-1", "region", `{"amount":"100000"}`, "profit")
	if replay.Code != 200 || replay.Body.String() != w.Body.String() {
		t.Fatalf("replay=%d %s", replay.Code, replay.Body.String())
	}
	assertError(t, fundingRequest(h, path+"/profits", "region-1", "region", `{"amount":"1"}`, "profit"), 409, "idempotency_conflict")
	assertError(t, fundingRequest(h, path+"/profits", "region-2", "region", `{"amount":"100000"}`, "profit"), 404, "not_found")
	for _, tc := range []struct {
		id, role string
		want     string
	}{{"region-1", "region", "100000"}, {"expert-1", "expert", "100000"}, {"technologist-1", "technologist", "100000"}, {"investor-1", "investor", "60000"}, {"investor-2", "investor", "40000"}} {
		card := responseObject(t, request(h, "GET", path, tc.id, tc.role), 200)
		field := "total_profit_amount"
		fields := ownerPoolFields
		if tc.role == "investor" {
			field = "my_payout_amount"
			fields = investorPoolFields + " my_invested_amount my_payout_amount"
		}
		assertFields(t, card, fields)
		if card[field] != tc.want || card["status"] != "funded" {
			t.Fatal(card)
		}
	}
	for _, actor := range []string{"region-1", "expert-1"} {
		items := listJSON[map[string]json.RawMessage](t, h, path+"/distributions", actor, strings.Split(actor, "-")[0])
		if len(items) != 1 || !reflect.DeepEqual(items[0], d) {
			t.Fatal(items)
		}
	}
	for _, id := range []string{"investor-1", "investor-2"} {
		items := listJSON[map[string]string](t, h, path+"/distributions?user_id=expert-1", id, "investor")
		if len(items) != 1 {
			t.Fatal(items)
		}
		assertFields(t, items[0], "id pool_id created_at status my_invested_amount my_amount")
		amount, invested := "60000", "600000"
		if id == "investor-2" {
			amount, invested = "40000", "400000"
		}
		if items[0]["my_amount"] != amount || items[0]["my_invested_amount"] != invested {
			t.Fatal(items)
		}
	}
	assertError(t, request(h, "GET", path+"/distributions", "technologist-1", "technologist"), 403, "forbidden")
	assertError(t, request(h, "GET", path+"/distributions", "region-2", "region"), 404, "not_found")
	bus := &events.Bus{}
	bus.Subscribe(s.RecordAudit)
	dispatcher := events.Dispatcher{Outbox: s, Bus: bus}
	if err := dispatcher.DispatchOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, role  string
		all, pool int
	}{
		{"region-1", "region", 6, 4}, {"region-2", "region", 0, -1}, {"expert-1", "expert", 6, 4}, {"technologist-1", "technologist", 2, 0}, {"technologist-2", "technologist", 1, -1}, {"investor-1", "investor", 3, 3}, {"investor-2", "investor", 2, 2},
	} {
		for _, filter := range []struct {
			query string
			count int
		}{{"", tc.all}, {"?pool_id=" + p["id"], tc.pool}, {"?problem_id=" + p["problem_id"], tc.all}, {"?pool_id=" + p["id"] + "&problem_id=" + p["problem_id"], tc.pool}} {
			if filter.count < 0 || tc.id == "region-2" && filter.query != "" {
				assertError(t, request(h, "GET", "/api/events"+filter.query, tc.id, tc.role), 404, "not_found")
				continue
			}
			items := listJSON[map[string]json.RawMessage](t, h, "/api/events"+filter.query, tc.id, tc.role)
			if len(items) != filter.count {
				t.Fatalf("%s %s count=%d want=%d", tc.id, filter.query, len(items), filter.count)
			}
			for _, event := range items {
				if string(event["name"]) != `"ProfitDistributed"` {
					if tc.role == "investor" {
						rawFields(t, event, "event_id name version occurred_at actor_id problem_id pool_id payload")
						if string(event["actor_id"]) != `"`+tc.id+`"` {
							t.Fatal(event)
						}
					}
					continue
				}
				var payload map[string]json.RawMessage
				if err := json.Unmarshal(event["payload"], &payload); err != nil {
					t.Fatal(err)
				}
				if tc.role == "investor" {
					rawFields(t, event, "event_id name version occurred_at pool_id payload")
					rawFields(t, payload, "distribution_id pool_id investor_id invested_amount amount")
					amount, invested := "60000", "600000"
					if tc.id == "investor-2" {
						amount, invested = "40000", "400000"
					}
					if string(payload["investor_id"]) != `"`+tc.id+`"` || string(payload["amount"]) != `"`+amount+`"` || string(payload["invested_amount"]) != `"`+invested+`"` {
						t.Fatal(payload)
					}
				} else {
					rawFields(t, event, "event_id name version occurred_at actor_id problem_id pool_id payload")
					rawFields(t, payload, "distribution_id pool_id profit_amount total_invested payouts")
					if string(event["actor_id"]) != `"region-1"` || string(payload["payouts"]) != string(d["payouts"]) {
						t.Fatal(event)
					}
				}
				if string(event["occurred_at"]) != string(d["created_at"]) || string(payload["distribution_id"]) != string(d["id"]) {
					t.Fatal(event)
				}
			}
		}
	}
	other := httpPool(t, h, "1", "region-2", "technologist-2")
	for _, actor := range []string{"expert-1", "investor-1"} {
		if items := listJSON[map[string]any](t, h, "/api/events?problem_id="+p["problem_id"]+"&pool_id="+other["id"], actor, strings.Split(actor, "-")[0]); len(items) != 0 {
			t.Fatal(items)
		}
	}
	assertError(t, request(h, "GET", "/api/events?problem_id="+other["problem_id"]+"&pool_id="+p["id"], "region-1", "region"), 404, "not_found")
	// A new successful request increases both totals; pool remains funded.
	rawObject(t, fundingRequest(h, path+"/profits", "region-1", "region", `{"amount":"100000"}`, "again"), 201)
	card := responseObject(t, request(h, "GET", path, "investor-1", "investor"), 200)
	if card["my_payout_amount"] != "120000" {
		t.Fatal(card)
	}
}

func TestProfitHTTPMaximumZeroPayoutAndNonparticipant(t *testing.T) {
	h, s := testHandler(t)
	p := httpPool(t, h, "2", "region-1", "technologist-1")
	path := "/api/pools/" + p["id"]
	for _, id := range []string{"investor-1", "investor-2"} {
		responseObject(t, fundingRequest(h, path+"/investments", id, "investor", `{"amount":"1"}`, "i"), 201)
	}
	rawObject(t, fundingRequest(h, path+"/profits", "region-1", "region", `{"amount":"1"}`, "one"), 201)
	items := listJSON[map[string]string](t, h, path+"/distributions", "investor-2", "investor")
	if len(items) != 1 || items[0]["my_amount"] != "0" {
		t.Fatal(items)
	}
	bus := &events.Bus{}
	bus.Subscribe(s.RecordAudit)
	dispatcher := events.Dispatcher{Outbox: s, Bus: bus}
	if err := dispatcher.DispatchOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	audit := listJSON[map[string]json.RawMessage](t, h, "/api/events?pool_id="+p["id"], "investor-2", "investor")
	if len(audit) != 2 {
		t.Fatal(audit)
	}
	var payload map[string]string
	if err := json.Unmarshal(audit[1]["payload"], &payload); err != nil || payload["amount"] != "0" {
		t.Fatalf("%v %v", payload, err)
	}
	q := httpPool(t, h, "9223372036854775807", "region-1", "technologist-1")
	qpath := "/api/pools/" + q["id"]
	responseObject(t, fundingRequest(h, qpath+"/investments", "investor-1", "investor", `{"amount":"9223372036854775807"}`, "i"), 201)
	w := fundingRequest(h, qpath+"/profits", "region-1", "region", `{"amount":"9223372036854775807"}`, "maximum")
	rawObject(t, w, 201)
	card := responseObject(t, request(h, "GET", qpath, "investor-1", "investor"), 200)
	if card["my_payout_amount"] != "9223372036854775807" {
		t.Fatal(card)
	}
	assertError(t, fundingRequest(h, qpath+"/profits", "region-1", "region", `{"amount":"1"}`, "overflow"), 409, "amount_overflow")
	replay := fundingRequest(h, qpath+"/profits", "region-1", "region", `{"amount":"9223372036854775807"}`, "maximum")
	if replay.Code != 200 || replay.Body.String() != w.Body.String() {
		t.Fatalf("%d %s", replay.Code, replay.Body.String())
	}
	for _, path := range []string{qpath + "/distributions", "/api/events?pool_id=" + q["id"], "/api/events?problem_id=" + q["problem_id"]} {
		assertError(t, request(h, "GET", path, "investor-2", "investor"), 404, "not_found")
	}
}

func TestProfitHTTPKeys(t *testing.T) {
	h, _ := testHandler(t)
	path := "/api/pools/unknown/profits"
	assertError(t, fundingRequest(h, path, "region-1", "region", `{"amount":"1"}`, ""), 400, "idempotency_key_required")
	for _, key := range []string{" ", " leading", "trailing ", "a/b", "a,b", "кириллица", strings.Repeat("a", 129)} {
		assertError(t, fundingRequest(h, path, "region-1", "region", `{"amount":"1"}`, key), 400, "invalid_idempotency_key")
	}
	for _, key := range []string{"a", "AZaz09._:-", strings.Repeat("A", 128)} {
		assertError(t, fundingRequest(h, path, "region-1", "region", `{"amount":"1"}`, key), 404, "not_found")
	}
}
