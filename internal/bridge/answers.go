package bridge

import (
	"crypto/ed25519"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/CreditsCommunity/wallet/internal/echo"
	"github.com/CreditsCommunity/wallet/internal/keys"
)

const (
	maxAnswer = 1 << 18
	// PageSize is the most records a list getter gives.
	PageSize = 100
)

func badAnswer(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrAnswer}, args...)...)
}

// fields reads the '|' fields of one record in order and keeps the first error.
type fields struct {
	f   []string
	i   int
	err error
}

func (r *fields) next() string {
	s := r.f[r.i]
	r.i++
	return s
}

func (r *fields) fail(what, s string) {
	if r.err == nil {
		if len(s) > 80 {
			s = s[:80]
		}
		r.err = badAnswer("field %d: %s %s", r.i, what, echo.Quote(s))
	}
}

// canonical reads digits without sign, spaces or leading zeros, up to 2^63-1.
func canonical(s string) (int64, bool) {
	if s == "" || len(s) > 19 || (len(s) > 1 && s[0] == '0') {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseInt(s, 10, 64)
	return v, err == nil
}

// count is an integer from 0.
func (r *fields) count() int64 {
	s := r.next()
	v, ok := canonical(s)
	if !ok {
		r.fail("integer", s)
	}
	return v
}

// orNone is an integer from 0, or -1 for none.
func (r *fields) orNone() int64 {
	if r.f[r.i] == "-1" {
		r.i++
		return -1
	}
	return r.count()
}

// upTo is an integer from 0 to max.
func (r *fields) upTo(max int64) int64 {
	s := r.next()
	v, ok := canonical(s)
	if !ok || v > max {
		r.fail("integer", s)
		return 0
	}
	return v
}

func (r *fields) flag() bool { return r.upTo(1) == 1 }

// millionths is an integer number of millionths.
func (r *fields) millionths() Units { return Units(r.count()) }

func parseDecimal(s string) (Units, bool) {
	whole, frac, dot := strings.Cut(s, ".")
	w, ok := canonical(whole)
	if !ok || !dot || len(frac) != unitDecimals || w > math.MaxInt64/int64(One)-1 {
		return 0, false
	}
	var f int64
	for i := 0; i < len(frac); i++ {
		if frac[i] < '0' || frac[i] > '9' {
			return 0, false
		}
		f = f*10 + int64(frac[i]-'0')
	}
	return Units(w*int64(One) + f), true
}

// decimal is a number with exactly 6 decimals.
func (r *fields) decimal() Units {
	s := r.next()
	v, ok := parseDecimal(s)
	if !ok {
		r.fail("amount", s)
	}
	return v
}

// address is a wallet in base58.
func (r *fields) address() ed25519.PublicKey {
	s := r.next()
	k, err := keys.ParseAddress(s)
	if err != nil || keys.Address(k) != s {
		r.fail("address", s)
		return nil
	}
	return k
}

// hexBytes is 0x and n bytes in lower-case hex.
func (r *fields) hexBytes(n int) []byte {
	s := r.next()
	b, err := hex.DecodeString(strings.TrimPrefix(s, "0x"))
	if err != nil || len(b) != n || s != "0x"+hex.EncodeToString(b) {
		r.fail("hex", s)
		return nil
	}
	return b
}

func (r *fields) when() time.Time { return time.UnixMilli(r.count()).UTC() }

// one reads a record of exactly n fields.
func one[T any](s string, n int, read func(*fields, *T)) (T, error) {
	var v, zero T
	if len(s) > maxAnswer {
		return zero, badAnswer("%d bytes", len(s))
	}
	f := strings.Split(s, "|")
	if len(f) != n {
		return zero, badAnswer("%d fields instead of %d", len(f), n)
	}
	r := &fields{f: f}
	if read(r, &v); r.err != nil {
		return zero, r.err
	}
	return v, nil
}

// maybe is one for a getter that answers "" when there is no such record.
func maybe[T any](s string, n int, read func(*fields, *T)) (*T, error) {
	if s == "" {
		return nil, nil
	}
	v, err := one(s, n, read)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// list reads at most PageSize records, one a line; "" is none.
func list[T any](s string, n int, read func(*fields, *T)) ([]T, error) {
	if s == "" {
		return nil, nil
	}
	if len(s) > maxAnswer {
		return nil, badAnswer("%d bytes", len(s))
	}
	lines := strings.Split(s, "\n")
	if len(lines) > PageSize {
		return nil, badAnswer("%d records, at most %d", len(lines), PageSize)
	}
	out := make([]T, 0, len(lines))
	for i, l := range lines {
		v, err := one(l, n, read)
		if err != nil {
			return nil, fmt.Errorf("record %d: %w", i+1, err)
		}
		out = append(out, v)
	}
	return out, nil
}

// ParseBalance reads balanceOf (Token) and getCsClaimable (Exchange).
func ParseBalance(s string) (Units, error) {
	v, ok := parseDecimal(s)
	if !ok {
		return 0, badAnswer("amount %s", echo.Quote(s[:min(len(s), 80)]))
	}
	return v, nil
}

// ---- Token -------------------------------------------------------------------------------------

// Params are Token's fees and bounds (getParams). The rates are millionths (0.005 is 5000).
type Params struct {
	BridgeFee, MinWithdrawal, SwapFeeRate, DelayThreshold, BridgeFeeRate Units
}

func ParseParams(s string) (Params, error) {
	p, err := one(s, 5, func(r *fields, v *Params) {
		v.BridgeFee, v.MinWithdrawal, v.SwapFeeRate, v.DelayThreshold, v.BridgeFeeRate =
			r.decimal(), r.decimal(), r.decimal(), r.decimal(), r.decimal()
	})
	if err == nil && (p.SwapFeeRate > One || p.BridgeFeeRate > One) {
		return Params{}, badAnswer("a fee rate above 1")
	}
	return p, err
}

// stateNormal is the state of a contract after the genesis (0 is before it).
const stateNormal = 3

// TokenState is what the wallet reads of Token's getState.
type TokenState struct {
	Normal  bool // the bridge has started
	Blocked bool
}

func ParseTokenState(s string) (TokenState, error) {
	return one(s, 7, func(r *fields, v *TokenState) {
		v.Normal, v.Blocked = r.upTo(stateNormal) == stateNormal, r.flag()
		r.count()
		r.orNone()
		r.count()
		r.orNone()
		r.count()
	})
}

// PauseLevel is how much Token's pause stops.
type PauseLevel int

const (
	NotPaused PauseLevel = iota
	SinglePause
	FullPause
)

// Pause is Token's pause as of its last recorded call (getPause).
type Pause struct {
	Kind      PauseLevel
	FullUntil time.Time // zero: none
}

func ParsePause(s string) (Pause, error) {
	return one(s, 6, func(r *fields, v *Pause) {
		v.Kind = PauseLevel(r.upTo(int64(FullPause)))
		r.count()
		for range 2 { // the nodes that paused
			if r.f[r.i] == "-1" {
				r.i++
			} else {
				r.hexBytes(32)
			}
		}
		r.orNone()
		if t := r.orNone(); t >= 0 {
			v.FullUntil = time.UnixMilli(t).UTC()
		}
		if v.Kind == FullPause && v.FullUntil.IsZero() {
			r.fail("full pause without its end", "-1")
		}
	})
}

// At is the level at the time of the node's last block: a full pause that has ended still reads as
// full until Token's next call, and counts as single.
func (p Pause) At(block time.Time) PauseLevel {
	if p.Kind == FullPause && !block.Before(p.FullUntil) {
		return SinglePause
	}
	return p.Kind
}

// ParseDailyCap reads the most one buy or withdrawal may move out of getVaultView.
func ParseDailyCap(s string) (Units, error) {
	return one(s, 9, func(r *fields, v *Units) {
		r.orNone()
		r.count()
		r.count()
		r.count()
		*v = r.millionths()
		r.count()
		r.flag()
		r.count()
		r.count()
	})
}

// OpenCredits is the room for new buys in Token (getOpenCredits).
type OpenCredits struct{ Open, ReservedFree, PerWallet int64 }

func ParseOpenCredits(s string) (OpenCredits, error) {
	return one(s, 3, func(r *fields, v *OpenCredits) { v.Open, v.ReservedFree, v.PerWallet = r.count(), r.count(), r.count() })
}

// CreditBuy is the kind of a credit made by toExchange; 1 is a conversion, 2 a buyback.
const CreditBuy = 0

// Credit is csUSDC on its way through Exchange (getCredit, getCreditsFrom): a buy has the amount
// less the swap fee, and is settled when Residual is 0.
type Credit struct {
	ID       int64
	Kind     int64
	Wallet   ed25519.PublicKey
	Amount   Units
	Price    Units // the highest price, 0 for any
	At       time.Time
	Residual Units
}

func readCredit(r *fields, v *Credit) {
	v.ID, v.Kind, v.Wallet = r.count(), r.upTo(2), r.hexBytes(32)
	v.Amount, v.Price, v.At, v.Residual = r.millionths(), r.millionths(), r.when(), r.millionths()
	if v.Residual > v.Amount {
		r.fail("residual above the amount", v.Residual.Contract())
	}
}

// ParseCredit reads getCredit; nil when Token no longer keeps it.
func ParseCredit(s string) (*Credit, error)   { return maybe(s, 7, readCredit) }
func ParseCredits(s string) ([]Credit, error) { return list(s, 7, readCredit) }

// BurnWithdrawal is the kind of a burn made by burnForEvm; 1 is a migration.
const BurnWithdrawal = 0

// Burn is a withdrawal request (getBurn, getBurnsFrom); Net is what can be collected.
type Burn struct {
	ID   int64
	Kind int64
	From ed25519.PublicKey
	To   string // 0x, lower case
	Net  Units
	At   time.Time
}

func readBurn(r *fields, v *Burn) {
	v.ID, v.Kind, v.From = r.count(), r.upTo(1), r.hexBytes(32)
	v.To = "0x" + hex.EncodeToString(r.hexBytes(20))
	v.Net = r.millionths()
	r.hexBytes(32)
	r.hexBytes(20)
	v.At = r.when()
}

func ParseBurn(s string) (*Burn, error)   { return maybe(s, 8, readBurn) }
func ParseBurns(s string) ([]Burn, error) { return list(s, 8, readBurn) }

// ---- Exchange ----------------------------------------------------------------------------------

// Band is the accepted price range (getBand). It stands until a newer one is applied, also when Day
// is before today; Day is -1 before the bridge has started.
type Band struct {
	Day              int64
	Ref, Floor, Ceil Units
}

func (b Band) check() error {
	if b.Day >= 0 && (b.Floor <= 0 || b.Floor > b.Ref || b.Ref > b.Ceil) {
		return badAnswer("price range %s to %s, reference %s", b.Floor, b.Ceil, b.Ref)
	}
	return nil
}

func ParseBand(s string) (Band, error) {
	b, err := one(s, 4, func(r *fields, v *Band) {
		v.Day, v.Ref, v.Floor, v.Ceil = r.orNone(), r.decimal(), r.decimal(), r.decimal()
	})
	if err == nil {
		err = b.check()
	}
	return b, err
}

// Market is the range with the last price and the 7-day average (getMarket), 0 for no trades.
type Market struct {
	Band
	LastPrice, Average Units
}

func ParseMarket(s string) (Market, error) {
	m, err := one(s, 6, func(r *fields, v *Market) {
		v.Ref, v.Floor, v.Ceil, v.Day = r.decimal(), r.decimal(), r.decimal(), r.orNone()
		v.LastPrice, v.Average = r.decimal(), r.decimal()
	})
	if err == nil {
		err = m.check()
	}
	return m, err
}

// Ask is an offer to sell CS.
type Ask struct {
	ID    int64
	Owner ed25519.PublicKey
	Price Units
	CS    Units // what is left of it
	At    time.Time
}

func readAsk(r *fields, v *Ask) {
	v.ID, v.Owner, v.Price, v.CS, v.At = r.count(), r.address(), r.decimal(), r.decimal(), r.when()
	if r.err == nil && (v.Price <= 0 || v.CS <= 0) {
		r.fail("offer without price or CS", v.Price.Contract())
	}
}

func ParseAsk(s string) (*Ask, error) { return maybe(s, 5, readAsk) }

// ParseAsks reads a page of the book (getAsks, getAsksFrom): lowest price first, then the oldest.
func ParseAsks(s string) ([]Ask, error) {
	l, err := list(s, 5, readAsk)
	for i := 1; i < len(l); i++ {
		if !before(l[i-1], l[i]) {
			return nil, badAnswer("offers %d and %d out of order", l[i-1].ID, l[i].ID)
		}
	}
	return l, err
}

func before(a, b Ask) bool { return a.Price < b.Price || a.Price == b.Price && a.ID < b.ID }

// Claims is the use of Exchange's table of CS to collect.
type Claims struct{ Used, Bound int64 }

// ParseClaims reads the claims out of Exchange's getBounds.
func ParseClaims(s string) (Claims, error) {
	return one(s, 6, func(r *fields, v *Claims) {
		for i := range 6 {
			t := r.next()
			a, b, ok := strings.Cut(t, "/")
			used, ok1 := canonical(a)
			bound, ok2 := canonical(b)
			if !ok || !ok1 || !ok2 || used > bound {
				r.fail("bound", t)
			}
			if i == 1 {
				*v = Claims{used, bound}
			}
		}
	})
}

// Claim is CS a wallet can collect.
type Claim struct {
	Wallet    ed25519.PublicKey
	CS        Units
	Untouched time.Time // since then
}

func ParseClaimList(s string) ([]Claim, error) {
	return list(s, 3, func(r *fields, v *Claim) { v.Wallet, v.CS, v.Untouched = r.address(), r.decimal(), r.when() })
}

// Window is the volume bought in 24 hours and the room left, as of Exchange's last recorded call:
// the real room is this or more (getCreditWindow).
type Window struct{ Applied, Room Units }

func ParseWindow(s string) (Window, error) {
	return one(s, 2, func(r *fields, v *Window) { v.Applied, v.Room = r.decimal(), r.decimal() })
}

// Applied is a buy Exchange has carried out: Spent of Amount bought CS, the rest comes back.
type Applied struct{ Amount, Spent Units }

// ParseApplied reads getCreditApplied; nil when it is not applied, or no longer kept.
func ParseApplied(s string) (*Applied, error) {
	return maybe(s, 4, func(r *fields, v *Applied) {
		v.Amount, v.Spent = r.decimal(), r.decimal()
		r.orNone()
		r.orNone()
		if v.Spent > v.Amount {
			r.fail("spent above the amount", v.Spent.Contract())
		}
	})
}

// ParseAskID reads what Exchange returns for a new offer: "ask <id>".
func ParseAskID(s string) (int64, error) {
	id, ok := canonical(strings.TrimPrefix(s, "ask "))
	if !ok || !strings.HasPrefix(s, "ask ") {
		return 0, badAnswer("new offer %s", echo.Quote(s[:min(len(s), 80)]))
	}
	return id, nil
}
