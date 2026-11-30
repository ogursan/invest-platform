package events

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

type memoryOutbox struct {
	items     []Event
	delivered []string
}

func (o *memoryOutbox) PendingEvents(context.Context) ([]Event, error) { return o.items, nil }
func (o *memoryOutbox) MarkDelivered(_ context.Context, id string) error {
	o.delivered = append(o.delivered, id)
	return nil
}

func TestBusRequiresRealSubscriberAndAllAcknowledgements(t *testing.T) {
	bus := &Bus{}
	if err := bus.Publish(context.Background(), Event{}); err == nil {
		t.Fatal("empty bus acknowledged event")
	}
	var received []string
	bus.Subscribe(func(_ context.Context, event Event) error { received = append(received, "audit:"+event.ID); return nil })
	failure := errors.New("subscriber unavailable")
	bus.Subscribe(func(_ context.Context, event Event) error {
		received = append(received, "second:"+event.ID)
		if event.ID == "failed" {
			return failure
		}
		return nil
	})
	outbox := &memoryOutbox{items: []Event{{ID: "failed"}, {ID: "ok"}}}
	dispatcher := Dispatcher{Bus: bus, Outbox: outbox}
	if err := dispatcher.DispatchOnce(context.Background()); !errors.Is(err, failure) {
		t.Fatalf("failure=%v", err)
	}
	if !reflect.DeepEqual(received, []string{"audit:failed", "second:failed", "audit:ok", "second:ok"}) {
		t.Fatalf("subscribers=%+v", received)
	}
	if !reflect.DeepEqual(outbox.delivered, []string{"ok"}) {
		t.Fatalf("acknowledgements=%+v", outbox.delivered)
	}
}

func TestCancelledDispatcherDoesNotPublish(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	bus := &Bus{}
	bus.Subscribe(func(context.Context, Event) error { t.Fatal("published after cancellation"); return nil })
	o := &memoryOutbox{items: []Event{{ID: "pending"}}}
	if err := (&Dispatcher{Bus: bus, Outbox: o}).DispatchOnce(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("error=%v", err)
	}
	if len(o.delivered) != 0 {
		t.Fatal("acknowledged after cancellation")
	}
}
