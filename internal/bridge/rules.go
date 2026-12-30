package bridge

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/sha3"

	"github.com/CreditsCommunity/wallet/internal/echo"
)

// The rules of the contracts that the wallet checks before a call: a refused call still costs its
// fee. They mirror the bridge repository, contracts/credits/src (Token Ledger, Exchange Book, Outer
// and CsClaims); the contracts decide.
const (
	MinAsk        = 10 * One
	MaxCS         = 100_000_000 * One
	MaxPrice      = 1_000_000 * One
	MinBuy        = One
	MinBought     = One // a wallet with nothing to collect gets nothing from a smaller buy
	MinCollect    = One / 1000
	MinSwapFee    = One / 20 // 0.05 csUSDC
	MaxFills      = 50
	MaxAsks       = 1000
	AsksPerWallet = 20
	// BuyReserve is the part of the 24-hour room that buys cannot use.
	BuyReserve = 50_000 * One
	// ClaimsReserve is the part of the claim table that new buyers cannot use.
	ClaimsReserve = 256
	claimEvict    = 180 * 24 * time.Hour
	// openForAll: from so many open buys Token takes only wallets with none open.
	openForAll = 768
)

// SwapFee is the fee of a buy, taken on the whole amount even when nothing is bought (rounded up).
func (p Params) SwapFee(amount Units) Units {
	f, _ := mulDiv(amount, p.SwapFeeRate, One, true)
	return max(MinSwapFee, f)
}

// WithdrawalFee is the fee of a withdrawal to Polygon (rounded down); none while blocked.
func (p Params) WithdrawalFee(amount Units, blocked bool) Units {
	if blocked {
		return 0
	}
	f, _ := mulDiv(amount, p.BridgeFeeRate, One, false)
	return min(amount, max(p.BridgeFee, f))
}

// Status is what decides whether an action is offered at all.
type Status struct {
	State TokenState
	Pause PauseLevel
	// PauseKnown is false when the pause could not be read: the bridge is then not shown as open.
	PauseKnown bool
	Band       Band
}

var (
	ErrNotStarted   = errors.New("the bridge has not started yet")
	ErrBlocked      = errors.New("the bridge is blocked: nothing can be bought or sold; offers can be cancelled, CS collected and csUSDC moved to Polygon")
	ErrPaused       = errors.New("the bridge is paused")
	ErrPauseUnknown = errors.New("the wallet could not read whether the bridge is paused")
)

func (s Status) started() error {
	if !s.State.Normal || s.Band.Day < 0 {
		return ErrNotStarted
	}
	return nil
}

// Describe is the state in a word, for scripts, and what it means.
func (s Status) Describe() (word, text string) {
	switch {
	case s.started() != nil:
		return "not_started", "not started yet"
	case s.State.Blocked:
		return "blocked", "BLOCKED: no offers or buys; cancel, collect and withdraw work"
	case !s.PauseKnown:
		return "unknown", "the wallet could not read whether it is paused: buys and withdrawals are refused"
	case s.Pause == FullPause:
		return "paused", "PAUSED: no buys or withdrawals"
	case s.Pause == SinglePause:
		return "partly_paused", "PARTLY PAUSED: no buys, only small withdrawals"
	}
	return "open", "open"
}

// SellOpen tells whether offers are taken now (nil), whatever their amount.
func (s Status) SellOpen() error {
	if err := s.started(); err != nil {
		return err
	}
	if s.State.Blocked {
		return ErrBlocked
	}
	return nil
}

// BuyOpen is SellOpen for buys.
func (s Status) BuyOpen() error {
	switch err := s.SellOpen(); {
	case err != nil:
		return err
	case !s.PauseKnown:
		return ErrPauseUnknown
	case s.Pause != NotPaused:
		return fmt.Errorf("%w: nothing can be bought now", ErrPaused)
	}
	return nil
}

// WithdrawOpen is SellOpen for withdrawals; a single pause still lets small ones through.
func (s Status) WithdrawOpen() error {
	switch {
	case !s.State.Normal:
		return ErrNotStarted
	case !s.PauseKnown:
		return ErrPauseUnknown
	case s.Pause == FullPause:
		return fmt.Errorf("%w: nothing can be moved to Polygon now", ErrPaused)
	}
	return nil
}

// Value is what cs costs at a price, in csUSDC (rounded down; 0 when it does not fit).
func Value(cs, price Units) Units {
	v, _ := mulDiv(cs, price, One, false)
	return v
}

// CheckSell refuses an offer Exchange would refuse, or that nobody could buy. mine is the number of
// the wallet's open offers.
func (s Status) CheckSell(cs, price Units, mine int) error {
	switch err := s.SellOpen(); {
	case err != nil:
		return err
	case cs < MinAsk:
		return fmt.Errorf("an offer has at least %s CS", MinAsk)
	case cs > MaxCS:
		return fmt.Errorf("an offer has at most %s CS", MaxCS)
	case price < s.Band.Floor || price > s.Band.Ceil || price > MaxPrice:
		return fmt.Errorf("the price %s is outside the accepted range, %s to %s csUSDC", price, s.Band.Floor, s.Band.Ceil)
	case mine >= AsksPerWallet:
		return fmt.Errorf("this wallet has %d open offers, the most allowed: cancel one first", mine)
	}
	return nil
}

// BuyInput is what a buy is checked against.
type BuyInput struct {
	Amount, MaxPrice Units // MaxPrice 0: any price
	Balance          Units
	Params           Params
	DailyCap         Units
	Open             OpenCredits
	Mine             int64   // the wallet's buys not settled yet
	Window           *Window // nil: could not be read
}

// CheckBuy refuses a buy the contracts would refuse, or that would buy less for want of room today.
func (s Status) CheckBuy(b BuyInput) error {
	switch err := s.BuyOpen(); {
	case err != nil:
		return err
	case b.Amount < MinBuy:
		return fmt.Errorf("a buy spends at least %s csUSDC", MinBuy)
	case b.Amount > b.DailyCap:
		return fmt.Errorf("a buy spends at most %s csUSDC", b.DailyCap)
	case b.MaxPrice < 0 || b.MaxPrice > MaxPrice:
		return fmt.Errorf("the highest price is at most %s csUSDC", MaxPrice)
	case b.MaxPrice > 0 && b.MaxPrice < s.Band.Floor:
		return fmt.Errorf("the highest price %s is below the accepted range, %s to %s csUSDC: nothing would be bought and the fee would be lost",
			b.MaxPrice, s.Band.Floor, s.Band.Ceil)
	case b.Amount > b.Balance:
		return fmt.Errorf("not enough csUSDC: the balance is %s", b.Balance)
	case b.Amount <= b.Params.SwapFee(b.Amount):
		return fmt.Errorf("the fee, %s csUSDC, takes the whole amount", b.Params.SwapFee(b.Amount))
	case b.Mine >= b.Open.PerWallet:
		return fmt.Errorf("this wallet has %d buys in progress, the most allowed: wait for one to finish", b.Mine)
	case b.Open.ReservedFree == 0 || b.Mine > 0 && b.Open.Open >= openForAll:
		return errors.New("too many buys are in progress on the bridge: try again later")
	}
	if b.Window != nil {
		room := max(0, b.Window.Room-BuyReserve)
		if net := b.Amount - b.Params.SwapFee(b.Amount); net > room {
			return fmt.Errorf("the bridge's limit for all buys in 24 hours leaves room for %s csUSDC now: the rest would buy nothing and still pay the fee", room)
		}
	}
	return nil
}

// CheckCollect refuses to collect less than Exchange delivers.
func CheckCollect(claimable Units) error {
	if claimable < MinCollect {
		return fmt.Errorf("there is nothing to collect (at least %s CS)", MinCollect)
	}
	return nil
}

// CheckWithdraw refuses a withdrawal Token would refuse; the address is checked by EVMAddress.
func (s Status) CheckWithdraw(amount, balance, dailyCap Units, p Params) error {
	fee := p.WithdrawalFee(amount, s.State.Blocked)
	net := amount - fee
	switch err := s.WithdrawOpen(); {
	case err != nil:
		return err
	case s.Pause == SinglePause && net >= p.DelayThreshold:
		return fmt.Errorf("%w: only withdrawals below %s csUSDC after the fee are accepted now", ErrPaused, p.DelayThreshold)
	case amount < p.MinWithdrawal || net <= 0:
		return fmt.Errorf("a withdrawal has at least %s csUSDC, and more than its fee of %s", p.MinWithdrawal, fee)
	case net > dailyCap:
		return fmt.Errorf("a withdrawal has at most %s csUSDC after the fee: split it", dailyCap)
	case amount > balance:
		return fmt.Errorf("not enough csUSDC: the balance is %s", balance)
	}
	return nil
}

// ClaimRoom tells whether a buy can credit the wallet at a time: it has something to collect, the
// table has room, or an old claim gives way (claims: the whole table, read when it is that full).
func ClaimRoom(claimable Units, c Claims, claims []Claim, at time.Time) bool {
	if claimable > 0 || c.Used < c.Bound-ClaimsReserve {
		return true
	}
	for _, x := range claims {
		if x.CS < MinCollect || at.Sub(x.Untouched) >= claimEvict {
			return true
		}
	}
	return false
}

// ---- the book ----------------------------------------------------------------------------------

// Book is the open offers, lowest price first.
type Book struct {
	Asks []Ask
	// Complete: every page was read; otherwise the reading stopped, and there are dearer offers the
	// wallet did not see.
	Complete bool
}

// NewBook joins pages read one after the other. The book can change in between: an offer seen twice
// counts once, as last read.
func NewBook(pages [][]Ask, complete bool) Book {
	last := map[int64]Ask{}
	for _, p := range pages {
		for _, a := range p {
			last[a.ID] = a
		}
	}
	b := Book{Asks: make([]Ask, 0, len(last)), Complete: complete}
	for _, a := range last {
		b.Asks = append(b.Asks, a)
	}
	sort.Slice(b.Asks, func(i, j int) bool { return before(b.Asks[i], b.Asks[j]) })
	return b
}

// Of is the offers of a wallet.
func (b Book) Of(owner ed25519.PublicKey) []Ask {
	var out []Ask
	for _, a := range b.Asks {
		if bytes.Equal(a.Owner, owner) {
			out = append(out, a)
		}
	}
	return out
}

// Estimate is what a buy would do to the book as read. Others can trade first: it is no promise.
type Estimate struct {
	Fee   Units // the swap fee, paid in any case
	CS    Units // bought
	Spent Units // csUSDC paid to the sellers
	Back  Units // csUSDC coming back
	Fills int
	Own   Units // of CS, what comes from the wallet's own offers
	// Incomplete: offers the wallet did not see could change the result
	Incomplete bool
	// Nothing: less than 1 CS for a wallet with nothing to collect, so Exchange skips the buy
	Nothing bool
}

// Average is the average price, 0 when nothing is bought.
func (e Estimate) Average() Units {
	if e.CS == 0 {
		return 0
	}
	p, _ := mulDiv(e.Spent, One, e.CS, false)
	return p
}

// EstimateBuy follows Exchange (Outer.credit, Book.take): from the first offer at or above the floor,
// at most the ceiling and the highest price, at most 50 offers, the wallet's own included.
func EstimateBuy(b Book, band Band, p Params, buyer ed25519.PublicKey, amount, maxPrice, claimable Units) Estimate {
	e := Estimate{Fee: p.SwapFee(amount)}
	budget := max(0, amount-e.Fee)
	hi := band.Ceil
	if maxPrice > 0 {
		hi = min(hi, maxPrice)
	}
	left := budget
	ended := false // by a price, the budget or the fills, not by the end of what was read
	for _, a := range b.Asks {
		if a.Price < band.Floor {
			continue
		}
		if e.Fills == MaxFills || a.Price > hi {
			ended = true
			break
		}
		q, _ := mulDiv(left, One, a.Price, false)
		if q = min(q, a.CS); q <= 0 {
			ended = true
			break
		}
		cost, _ := mulDiv(q, a.Price, One, true)
		left -= cost
		e.CS += q
		e.Fills++
		if bytes.Equal(a.Owner, buyer) {
			e.Own += q
		}
	}
	e.Incomplete = !b.Complete && !ended && left > 0 && e.Fills < MaxFills
	if claimable == 0 && e.CS < MinBought {
		e.CS, e.Fills, e.Own, left, e.Nothing = 0, 0, 0, budget, true
	}
	e.Spent, e.Back = budget-left, left
	return e
}

// ---- arguments ---------------------------------------------------------------------------------

// AskText is the text of the CS transfer that makes an offer.
func AskText(price Units) string { return "ask|" + price.String() }

// EVMAddress reads a Polygon address and gives it in lower case, as Token takes it. A mixed-case
// address must have a right checksum (EIP-55). refused are addresses that cannot receive: the vault
// and the USDC contract.
func EVMAddress(text string, refused ...string) (string, error) {
	s := strings.TrimSpace(text)
	raw, ok := strings.CutPrefix(s, "0x")
	b, err := hex.DecodeString(raw)
	if !ok || err != nil || len(b) != 20 {
		return "", fmt.Errorf("%s: not a Polygon address (0x and 40 hex digits)", echo.Quote(text))
	}
	lower := strings.ToLower(raw)
	if raw != lower && raw != strings.ToUpper(raw) && raw != checksum(lower) {
		return "", fmt.Errorf("%s: the capital letters do not match the address: a character is wrong", echo.Quote(text))
	}
	if bytes.Equal(b, make([]byte, 20)) {
		return "", errors.New("the zero address belongs to nobody")
	}
	for _, r := range refused {
		if strings.EqualFold(r, s) {
			return "", errors.New("this is an address of the bridge or of USDC itself: nobody could collect there")
		}
	}
	return "0x" + lower, nil
}

// ShowEVM is an address with its EIP-55 capitals, to compare with other wallets.
func ShowEVM(lower string) string { return "0x" + checksum(strings.TrimPrefix(lower, "0x")) }

func checksum(lower string) string {
	h := sha3.NewLegacyKeccak256()
	h.Write([]byte(lower))
	sum := h.Sum(nil)
	out := []byte(lower)
	for i, c := range out {
		if c >= 'a' && c <= 'f' && sum[i/2]>>(4*(1-i%2))&0xf >= 8 {
			out[i] = c - 'a' + 'A'
		}
	}
	return string(out)
}
