package httpapi

import (
	"encoding/json"
	"errors"

	"github.com/ogursan/invest-platform/internal/events"
	"github.com/ogursan/invest-platform/internal/storage"
)

// Projection only changes HTTP output; full envelopes remain available to the
// owner, expert, outbox and audit subscriber, including on redelivery.
func projectEvent(actor storage.User, event events.Event) (any, error) {
	if actor.Role != "investor" || event.Name != "ProfitDistributed" {
		return event, nil
	}
	var payload struct {
		DistributionID string `json:"distribution_id"`
		PoolID         string `json:"pool_id"`
		Payouts        []struct {
			InvestorID     string `json:"investor_id"`
			InvestedAmount string `json:"invested_amount"`
			Amount         string `json:"amount"`
		} `json:"payouts"`
	}
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		return nil, err
	}
	for _, payout := range payload.Payouts {
		if payout.InvestorID == actor.ID {
			return map[string]any{
				"event_id": event.ID, "name": event.Name, "version": event.Version,
				"occurred_at": event.OccurredAt, "pool_id": event.PoolID,
				"payload": map[string]string{
					"distribution_id": payload.DistributionID, "pool_id": payload.PoolID,
					"investor_id": payout.InvestorID, "invested_amount": payout.InvestedAmount, "amount": payout.Amount,
				},
			}, nil
		}
	}
	return nil, errors.New("participant missing from distribution event")
}
