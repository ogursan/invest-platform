// Package events provides a synchronous in-process bus and an outbox dispatcher.
// HTTP mutations only persist events; this worker publishes committed records.
package events

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"
)

type Event struct {
	ID         string          `json:"event_id"`
	Name       string          `json:"name"`
	Version    int             `json:"version"`
	OccurredAt string          `json:"occurred_at"`
	ActorID    string          `json:"actor_id"`
	ProblemID  string          `json:"problem_id"`
	PoolID     *string         `json:"pool_id"`
	Payload    json.RawMessage `json:"payload"`
}

type Subscriber func(context.Context, Event) error

// Register subscribers before publishing; the topology is immutable while running.
type Bus struct{ subscribers []Subscriber }

func (b *Bus) Subscribe(subscriber Subscriber) { b.subscribers = append(b.subscribers, subscriber) }

func (b *Bus) Publish(ctx context.Context, event Event) error {
	if len(b.subscribers) == 0 {
		return errors.New("event bus has no subscribers")
	}
	for _, subscriber := range b.subscribers {
		if err := subscriber(ctx, event); err != nil {
			return err
		}
	}
	return nil
}

type Outbox interface {
	PendingEvents(context.Context) ([]Event, error)
	MarkDelivered(context.Context, string) error
}

type Dispatcher struct {
	Outbox   Outbox
	Bus      *Bus
	Interval time.Duration
}

// DispatchOnce acknowledges only successful deliveries. A failed record remains
// pending, while unrelated records can still be delivered in this batch.
func (d *Dispatcher) DispatchOnce(ctx context.Context) error {
	batch, err := d.Outbox.PendingEvents(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for _, event := range batch {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := d.Bus.Publish(ctx, event); err != nil {
			failures = append(failures, err)
			continue
		}
		if err := d.Outbox.MarkDelivered(ctx, event.ID); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// Run retries immediately on startup and periodically until cancelled.
func (d *Dispatcher) Run(ctx context.Context) {
	interval := d.Interval
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := d.DispatchOnce(ctx); err != nil && ctx.Err() == nil {
			slog.Error("outbox delivery failed; will retry", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
