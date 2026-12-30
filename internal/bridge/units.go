// Package bridge is what the wallet knows of the USDC bridge's contracts Token (csUSDC) and Exchange:
// how their answers are read, which calls they would refuse, what a buy would give, and the
// arguments of the calls. It talks to no node.
//
// The answers come from contracts through a node, so they are untrusted: the number of fields is
// exact, every number is canonical and bounded, and anything else is ErrAnswer, never a zero value.
package bridge

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/CreditsCommunity/wallet/internal/amount"
	"github.com/CreditsCommunity/wallet/internal/echo"
)

// Units is a CS amount, a csUSDC amount or a price (csUSDC for one CS) in millionths, as the
// contracts keep them. No floating point.
type Units int64

// One is 1 CS, 1 csUSDC or a price of 1.
const One Units = 1_000_000

const unitDecimals = 6

// String is the plain decimal without trailing zeros ("0.0105"), as the calls take it.
func (u Units) String() string {
	s := u.Contract()
	return strings.TrimSuffix(strings.TrimRight(s, "0"), ".")
}

// Contract is the decimal as the contracts write it, with 6 decimals ("0.010500").
func (u Units) Contract() string {
	sign, v := "", uint64(u)
	if u < 0 {
		sign, v = "-", -v
	}
	return fmt.Sprintf("%s%d.%06d", sign, v/uint64(One), v%uint64(One))
}

// Amount is the same number as a CS amount of the wallet (18 decimals).
func (u Units) Amount() amount.Amount {
	return amount.FromUnits(new(big.Int).Mul(big.NewInt(int64(u)), big.NewInt(1_000_000_000_000)))
}

// ParseUnits reads what a user typed: more than 0, at most 6 decimals (trailing zeros aside). The
// contracts refuse more decimals, they never cut them.
func ParseUnits(text string) (Units, error) {
	s, err := amount.ParseToken(text, unitDecimals)
	if err != nil {
		return 0, err
	}
	whole, frac, _ := strings.Cut(s, ".")
	v, err := strconv.ParseInt(whole+frac+strings.Repeat("0", unitDecimals-len(frac)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: too large", echo.Quote(text))
	}
	return Units(v), nil
}

// mulDiv is a*b/c rounded down, or up; ok is false when it does not fit.
func mulDiv(a, b, c Units, up bool) (Units, bool) {
	q, r := new(big.Int).QuoRem(new(big.Int).Mul(big.NewInt(int64(a)), big.NewInt(int64(b))), big.NewInt(int64(c)), new(big.Int))
	if up && r.Sign() > 0 {
		q.Add(q, big.NewInt(1))
	}
	if !q.IsInt64() {
		return math.MaxInt64, false
	}
	return Units(q.Int64()), true
}

// ErrAnswer is an answer of a contract that is not of its format.
var ErrAnswer = errors.New("the contract's answer is not of the expected form")
