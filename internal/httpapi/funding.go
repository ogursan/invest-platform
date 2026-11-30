package httpapi

import (
	"net/http"
	"strings"

	"github.com/ogursan/invest-platform/internal/storage"
)

func (h *Handler) serveFunding(w http.ResponseWriter, r *http.Request) bool {
	var route, id, allow string
	switch {
	case r.URL.Path == "/api/pools":
		route, allow = "pools", "GET, POST"
	case strings.HasPrefix(r.URL.Path, "/api/pools/"):
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/pools/"), "/")
		if parts[0] == "" {
			return false
		}
		id = parts[0]
		switch {
		case len(parts) == 1:
			route, allow = "pool", "GET"
		case len(parts) == 2 && parts[1] == "investments":
			route, allow = "investments", "GET, POST"
		case len(parts) == 2 && parts[1] == "profits":
			route, allow = "profits", "POST"
		case len(parts) == 2 && parts[1] == "distributions":
			route, allow = "distributions", "GET"
		default:
			return false
		}
	default:
		return false
	}
	if !strings.Contains(", "+allow+", ", ", "+r.Method+", ") {
		w.Header().Set("Allow", allow)
		writeError(w, 405, "method_not_allowed", "Метод не поддерживается")
		return true
	}
	actor, _ := CurrentUser(r.Context())
	if r.Method == http.MethodPost && ((route == "pools" || route == "profits") && actor.Role != "region" || route == "investments" && actor.Role != "investor") || (route == "investments" || route == "distributions") && actor.Role == "technologist" {
		operationError(w, storage.ErrForbidden)
		return true
	}
	var result any
	var err error
	status := http.StatusOK
	if r.Method == http.MethodPost {
		fields, amountField := []string{"amount"}, "amount"
		if route == "pools" {
			fields, amountField = []string{"match_id", "target_amount"}, "target_amount"
		}
		raw, ok := decodeObject(w, r, fields)
		if !ok {
			return true
		}
		var matchID string
		if route == "pools" {
			input, ok := validateStrings(w, raw, []string{"match_id"})
			if !ok {
				return true
			}
			matchID = input["match_id"]
		}
		amount, parseErr := storage.ParsePositiveMoney(raw[amountField])
		if parseErr != nil {
			operationError(w, parseErr)
			return true
		}
		status = http.StatusCreated
		if route == "pools" {
			pool, createErr := h.store.CreatePool(r.Context(), actor, matchID, amount)
			result, err = pool.Projection(actor), createErr
		} else {
			var replay bool
			if route == "profits" {
				result, replay, err = h.store.CreateProfit(r.Context(), actor, id, amount, r.Header.Get("Idempotency-Key"))
			} else {
				result, replay, err = h.store.CreateInvestment(r.Context(), actor, id, amount, r.Header.Get("Idempotency-Key"))
			}
			if replay {
				status = http.StatusOK
			}
		}
	} else {
		switch route {
		case "pools":
			pools, queryErr := h.store.Pools(r.Context(), actor)
			items := make([]map[string]any, 0, len(pools))
			for _, pool := range pools {
				items = append(items, pool.Projection(actor))
			}
			result, err = map[string]any{"items": items}, queryErr
		case "pool":
			pool, queryErr := h.store.Pool(r.Context(), actor, id)
			result, err = pool.Projection(actor), queryErr
		case "investments":
			items, queryErr := h.store.Investments(r.Context(), actor, id)
			result, err = map[string]any{"items": items}, queryErr
		case "distributions":
			distributions, queryErr := h.store.Distributions(r.Context(), actor, id)
			items := make([]any, 0, len(distributions))
			for _, distribution := range distributions {
				items = append(items, distribution.Projection(actor))
			}
			result, err = map[string]any{"items": items}, queryErr
		}
	}
	if err != nil {
		operationError(w, err)
	} else {
		writeJSON(w, status, result)
	}
	return true
}
