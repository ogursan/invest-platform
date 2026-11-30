package storage

import (
	"errors"
	"math"
	"math/rand"
	"reflect"
	"testing"
)

func TestDistributionEngine(t *testing.T) {
	for _, tc := range []struct {
		name           string
		profit, target Money
		input          []Investment
		want           []Payout
	}{
		{"example", 100000, 1000000, []Investment{{InvestorID: "investor-1", Amount: 600000}, {InvestorID: "investor-2", Amount: 400000}}, []Payout{{"investor-1", 600000, 60000}, {"investor-2", 400000, 40000}}},
		{"equal", 2, 3, []Investment{{InvestorID: "c", Amount: 1}, {InvestorID: "b", Amount: 1}, {InvestorID: "a", Amount: 1}}, []Payout{{"a", 1, 1}, {"b", 1, 1}, {"c", 1, 0}}},
		{"aggregate", 2, 3, []Investment{{InvestorID: "a", Amount: 1}, {InvestorID: "b", Amount: 1}, {InvestorID: "a", Amount: 1}}, []Payout{{"a", 2, 1}, {"b", 1, 1}}},
		{"ascii", 1, 3, []Investment{{InvestorID: "a", Amount: 1}, {InvestorID: "A", Amount: 1}, {InvestorID: "10", Amount: 1}}, []Payout{{"10", 1, 1}, {"A", 1, 0}, {"a", 1, 0}}},
		{"max-product", math.MaxInt64, math.MaxInt64, []Investment{{InvestorID: "a", Amount: math.MaxInt64 - 1}, {InvestorID: "b", Amount: 1}}, []Payout{{"a", math.MaxInt64 - 1, math.MaxInt64 - 1}, {"b", 1, 1}}},
		{"max-rounding", math.MaxInt64, 2, []Investment{{InvestorID: "a", Amount: 1}, {InvestorID: "b", Amount: 1}}, []Payout{{"a", 1, 4611686018427387904}, {"b", 1, 4611686018427387903}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rng := rand.New(rand.NewSource(1))
			for n := 0; n < 20; n++ {
				rng.Shuffle(len(tc.input), func(i, j int) { tc.input[i], tc.input[j] = tc.input[j], tc.input[i] })
				original := append([]Investment(nil), tc.input...)
				got, err := Distribute(tc.profit, tc.target, tc.input)
				if err != nil || !reflect.DeepEqual(got, tc.want) || !reflect.DeepEqual(original, tc.input) {
					t.Fatalf("got=%v want=%v err=%v", got, tc.want, err)
				}
				var total Money
				for _, p := range got {
					total += p.Amount
				}
				if total != tc.profit {
					t.Fatalf("sum=%d", total)
				}
			}
		})
	}
}

func TestDistributionEngineInvalidInputs(t *testing.T) {
	for _, tc := range []struct {
		profit, target Money
		input          []Investment
		want           error
	}{
		{0, 1, []Investment{{InvestorID: "a", Amount: 1}}, ErrInvalidAmount},
		{-1, 1, []Investment{{InvestorID: "a", Amount: 1}}, ErrInvalidAmount},
		{1, 0, []Investment{{InvestorID: "a", Amount: 1}}, ErrInvalidAmount},
		{1, 1, nil, ErrInvalidAmount},
		{1, 1, []Investment{{InvestorID: "a", Amount: 0}}, ErrInvalidAmount},
		{1, 1, []Investment{{InvestorID: "a", Amount: -1}}, ErrInvalidAmount},
		{1, 1, []Investment{{Amount: 1}}, ErrInvalidAmount},
		{1, 2, []Investment{{InvestorID: "a", Amount: 1}}, ErrPoolNotFunded},
		{1, 1, []Investment{{InvestorID: "a", Amount: 2}}, ErrPoolNotFunded},
		{1, math.MaxInt64, []Investment{{InvestorID: "a", Amount: math.MaxInt64}, {InvestorID: "a", Amount: 1}}, ErrAmountOverflow},
	} {
		if _, err := Distribute(tc.profit, tc.target, tc.input); !errors.Is(err, tc.want) {
			t.Fatalf("got=%v want=%v", err, tc.want)
		}
	}
}
