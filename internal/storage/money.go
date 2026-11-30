package storage

import (
	"encoding/json"
	"errors"
	"strconv"
)

var ErrInvalidAmount = errors.New("invalid_amount")

// Money is an exact number of minor currency units. JSON never uses numbers,
// including for values above the exact-integer range of JavaScript Number.
type Money int64

func (m Money) MarshalJSON() ([]byte, error) {
	return json.Marshal(strconv.FormatInt(int64(m), 10))
}

func ParsePositiveMoney(raw json.RawMessage) (Money, error) {
	var value string
	if json.Unmarshal(raw, &value) != nil || len(value) == 0 || value[0] < '1' || value[0] > '9' {
		return 0, ErrInvalidAmount
	}
	for _, c := range value {
		if c < '0' || c > '9' {
			return 0, ErrInvalidAmount
		}
	}
	amount, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return 0, ErrInvalidAmount
	}
	return Money(amount), nil
}

var (
	ErrIdempotencyKeyRequired = errors.New("idempotency_key_required")
	ErrInvalidIdempotencyKey  = errors.New("invalid_idempotency_key")
)

func ValidateIdempotencyKey(key string) error {
	if key == "" {
		return ErrIdempotencyKeyRequired
	}
	if len(key) > 128 {
		return ErrInvalidIdempotencyKey
	}
	for _, c := range key {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == ':' || c == '-') {
			return ErrInvalidIdempotencyKey
		}
	}
	return nil
}
