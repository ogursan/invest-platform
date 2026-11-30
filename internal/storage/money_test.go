package storage

import (
	"encoding/json"
	"math"
	"testing"
)

func TestMoneyExactFormatAndRange(t *testing.T) {
	for _, raw := range []string{"", `null`, `0`, `1`, `true`, `[]`, `{}`, `""`, `"0"`, `"00"`, `"01"`, `"+1"`, `"-1"`, `" 1"`, `"1 "`, `"1.0"`, `"1e3"`, `"１２"`, `"١"`, `"9223372036854775808"`, `"999999999999999999999999"`} {
		if _, err := ParsePositiveMoney(json.RawMessage(raw)); err != ErrInvalidAmount {
			t.Fatalf("accepted %q: %v", raw, err)
		}
	}
	for _, tc := range []struct {
		raw  string
		want Money
	}{{`"1"`, 1}, {`"9007199254740993"`, 9007199254740993}, {`"9223372036854775807"`, math.MaxInt64}} {
		got, err := ParsePositiveMoney(json.RawMessage(tc.raw))
		if err != nil || got != tc.want {
			t.Fatalf("parse %s = %d, %v", tc.raw, got, err)
		}
		body, err := json.Marshal(got)
		if err != nil || string(body) != tc.raw {
			t.Fatalf("roundtrip = %s, %v", body, err)
		}
	}
	if body, err := json.Marshal(Money(0)); err != nil || string(body) != `"0"` {
		t.Fatalf("zero=%s %v", body, err)
	}
}
