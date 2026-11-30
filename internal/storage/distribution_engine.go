package storage

import (
	"errors"
	"math"
	"math/big"
	"sort"
)

var (
	ErrAmountOverflow = errors.New("amount_overflow")
	ErrPoolNotFunded  = errors.New("pool_not_funded")
)

type Payout struct {
	InvestorID     string `json:"investor_id"`
	InvestedAmount Money  `json:"invested_amount"`
	Amount         Money  `json:"amount"`
}

// Distribute is a pure largest-remainder calculation. It neither changes its
// inputs nor reads storage; each investor receives one result, including zero.
func Distribute(profit, target Money, investments []Investment) ([]Payout, error) {
	if profit <= 0 || target <= 0 || len(investments) == 0 {
		return nil, ErrInvalidAmount
	}
	weights := make(map[string]Money)
	var total Money
	for _, investment := range investments {
		if investment.Amount <= 0 || investment.InvestorID == "" {
			return nil, ErrInvalidAmount
		}
		if investment.Amount > math.MaxInt64-total {
			return nil, ErrAmountOverflow
		}
		total += investment.Amount
		weights[investment.InvestorID] += investment.Amount // bounded by total
	}
	if total != target {
		return nil, ErrPoolNotFunded
	}
	type share struct {
		payout    Payout
		remainder *big.Int
	}
	shares := make([]share, 0, len(weights))
	left := profit
	for id, weight := range weights {
		product := new(big.Int).Mul(big.NewInt(int64(profit)), big.NewInt(int64(weight)))
		whole, remainder := new(big.Int), new(big.Int)
		whole.QuoRem(product, big.NewInt(int64(total)), remainder)
		amount := Money(whole.Int64()) // 0 <= whole <= profit <= MaxInt64
		left -= amount
		shares = append(shares, share{Payout{id, weight, amount}, remainder})
	}
	sort.Slice(shares, func(i, j int) bool {
		if order := shares[i].remainder.Cmp(shares[j].remainder); order != 0 {
			return order > 0
		}
		return shares[i].payout.InvestorID < shares[j].payout.InvestorID
	})
	// The sum of fractional remainders is less than the number of investors.
	for i := Money(0); i < left; i++ {
		shares[i].payout.Amount++
	}
	sort.Slice(shares, func(i, j int) bool { return shares[i].payout.InvestorID < shares[j].payout.InvestorID })
	result := make([]Payout, len(shares))
	for i, share := range shares {
		result[i] = share.payout
	}
	return result, nil
}
