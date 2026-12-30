package wallet

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/wallet/internal/bridge"
	"github.com/CreditsCommunity/wallet/internal/keys"
	"github.com/CreditsCommunity/wallet/internal/tx"
	"github.com/CreditsCommunity/wallet/thrift/general"
)

func addr(b byte) ed25519.PublicKey { return bytes.Repeat([]byte{b}, 32) }

// fakeBridge answers getters from its records.
type fakeBridge struct {
	asks    []string // the book, in order
	credits []string // by id
	burns   []string
	text    map[string]string
	calls   []string
	onCall  func(method string, n int) // n: how many calls so far
}

func (f *fakeBridge) bridge(account ed25519.PublicKey) *Bridge {
	return &Bridge{Addresses: bridge.Addresses{Token: addr(1), Exchange: addr(2)}, Account: account, get: f.get}
}

func (f *fakeBridge) get(_ context.Context, _ ed25519.PublicKey, method string, params ...*general.Variant) (*general.Variant, error) {
	f.calls = append(f.calls, method)
	if f.onCall != nil {
		f.onCall(method, len(f.calls))
	}
	page := func(l []string, from, n int) *general.Variant {
		from = min(from, len(l))
		return vString(strings.Join(l[from:min(len(l), from+n)], "\n"))
	}
	switch method {
	case "getAsksFrom":
		return page(f.asks, int(*params[0].VInt), int(*params[1].VInt)), nil
	case "getCreditsFrom":
		return page(f.credits, int(*params[0].VLong), int(*params[1].VInt)), nil
	case "getBurnsFrom":
		return page(f.burns, int(*params[0].VLong), int(*params[1].VInt)), nil
	case "getNextCreditId":
		return vLong(int64(len(f.credits))), nil
	}
	if t, ok := f.text[method]; ok {
		return vString(t), nil
	}
	return nil, errors.New("the node failed")
}

func askLine(id int, owner byte, price, cs string) string {
	return fmt.Sprintf("%d|%s|%s|%s|1700000000000", id, keys.Address(addr(owner)), price, cs)
}

func creditLine(id, kind int, wallet byte, units, price, residual int) string {
	return fmt.Sprintf("%d|%d|0x%s|%d|%d|1700000000000|%d", id, kind, strings.Repeat(fmt.Sprintf("%02x", wallet), 32), units, price, residual)
}

const evmA = "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed"

func burnLine(id int, from byte, to string, units int) string {
	return fmt.Sprintf("%d|0|0x%s|%s|%d|0x%s|0x%s|1700000000000", id, strings.Repeat(fmt.Sprintf("%02x", from), 32), to, units,
		strings.Repeat("0", 64), strings.Repeat("0", 40))
}

func TestBridgeBookPages(t *testing.T) {
	ctx := context.Background()
	fill := func(n int) []string {
		var l []string
		for i := range n {
			l = append(l, askLine(i, 3, fmt.Sprintf("0.%06d", 10_000+i), "10.000000"))
		}
		return l
	}
	for _, n := range []int{0, 1, 99, 100, 101, 190, 1000} {
		f := &fakeBridge{asks: fill(n)}
		book, err := f.bridge(addr(3)).Book(ctx)
		if err != nil || !book.Complete || len(book.Asks) != n || len(book.Of(addr(3))) != n {
			t.Errorf("%d offers: %d read, complete %v, %v", n, len(book.Asks), book.Complete, err)
		}
	}
	// an offer goes between two pages: without the overlap offer 100 would be skipped unseen
	f := &fakeBridge{asks: fill(250)}
	f.onCall = func(_ string, n int) {
		if n == 2 {
			f.asks = f.asks[1:]
		}
	}
	book, err := f.bridge(addr(3)).Book(ctx)
	if err != nil || !book.Complete || len(book.Asks) != 249 || book.Asks[0].ID != 1 {
		t.Errorf("a moving book: %d read, complete %v, %v", len(book.Asks), book.Complete, err)
	}
	// it never stops moving: incomplete, and the wallet gives up
	f = &fakeBridge{asks: fill(250)}
	f.onCall = func(string, int) { f.asks = f.asks[1:] }
	if book, err = f.bridge(addr(3)).Book(ctx); err != nil || book.Complete || len(f.calls) != 2*bookTries {
		t.Errorf("a book that never stands still: complete %v, %d calls, %v", book.Complete, len(f.calls), err)
	}
}

func TestBridgeStatus(t *testing.T) {
	ctx, end := context.Background(), time.UnixMilli(1701036802000)
	node := "0x" + strings.Repeat("ab", 32)
	f := &fakeBridge{text: map[string]string{"getState": "3|0|0|1|3|1699999200000|0", "getBand": "5|0.010000|0.009500|0.012000",
		"getPause": "2|1|" + node + "|" + node + "|1700777602000|1701036802000"}}
	b := f.bridge(addr(3))
	if s, err := b.Status(ctx, end.Add(-time.Second)); err != nil || s.Pause != bridge.FullPause || !s.PauseKnown {
		t.Error(s, err)
	}
	if s, err := b.Status(ctx, end); err != nil || s.Pause != bridge.SinglePause {
		t.Error(s, err)
	}
	// what a real node answers for a getter that reads the block time: unknown, not open
	f.text["getPause"] = "Credits Node error: Failure: "
	if s, err := b.Status(ctx, end); err != nil || s.PauseKnown {
		t.Error(s, err)
	}
	f.text["getBand"] = "5|0.010000|0.009500"
	if _, err := b.Status(ctx, end); !errors.Is(err, bridge.ErrAnswer) {
		t.Error(err)
	}
}

func TestBridgeOpenBuys(t *testing.T) {
	f := &fakeBridge{text: map[string]string{"getOpenCredits": "3|256|8"}}
	for i := range 150 {
		f.credits = append(f.credits, creditLine(i, 0, 4, 1000, 0, 0))
	}
	f.credits[120] = creditLine(120, 0, 3, 1000, 0, 5)
	f.credits[130] = creditLine(130, 1, 3, 1000, 0, 5) // a conversion, not a buy
	f.credits[140] = creditLine(140, 0, 3, 1000, 0, 0) // settled
	_, mine, err := f.bridge(addr(3)).openBuys(context.Background())
	if err != nil || len(mine) != 1 || mine[0].ID != 120 {
		t.Error(mine, err)
	}
}

func TestBridgeFind(t *testing.T) {
	const cs = bridge.One
	f := &fakeBridge{
		asks:    []string{askLine(7, 3, "0.010000", "50.000000"), askLine(8, 4, "0.010000", "50.000000"), askLine(9, 3, "0.010000", "40.000000")},
		credits: []string{creditLine(0, 0, 3, 99_900_000, 12_000, 0), creditLine(1, 0, 4, 99_900_000, 12_000, 0), creditLine(2, 0, 3, 99_900_000, 12_000, 1)},
		burns:   []string{burnLine(0, 3, evmA, 95_000_000), burnLine(1, 3, evmA, 95_000_000)},
		text:    map[string]string{"getAsk": "", "getCsClaimable": "3.000000"},
	}
	for _, c := range []struct {
		name  string
		op    BridgeOp
		found bool
		id    int64
	}{
		{"offer, part bought", BridgeOp{Kind: KindBridgeSell, CS: 50 * cs, Price: 10_000, Known: []int64{7}, ID: -1}, true, 9},
		{"offer known before", BridgeOp{Kind: KindBridgeSell, CS: 50 * cs, Price: 10_000, Known: []int64{7, 9}, ID: -1}, false, -1},
		{"offer at another price", BridgeOp{Kind: KindBridgeSell, CS: 50 * cs, Price: 10_001, ID: -1}, false, -1},
		{"offer with its number", BridgeOp{Kind: KindBridgeSell, ID: 44}, true, 44},
		{"cancel", BridgeOp{Kind: KindBridgeCancel, Ask: 5, ID: -1}, true, 5},
		{"buy, not the older equal one", BridgeOp{Kind: KindBridgeBuy, Net: 99_900_000, Price: 12_000, From: 1, ID: -1}, true, 2},
		{"buy not there", BridgeOp{Kind: KindBridgeBuy, Net: 99_900_000, Price: 0, From: 1, ID: -1}, false, -1},
		{"collected", BridgeOp{Kind: KindBridgeCollect, Before: 4 * cs, ID: -1}, true, -1},
		{"not collected", BridgeOp{Kind: KindBridgeCollect, Before: 3 * cs, ID: -1}, false, -1},
		{"withdrawal", BridgeOp{Kind: KindBridgeWithdraw, Net: 95 * cs, Spend: 96 * cs, To: evmA, From: 1, ID: -1}, true, 1},
		{"withdrawal without fee, blocked meanwhile", BridgeOp{Kind: KindBridgeWithdraw, Net: 94 * cs, Spend: 95 * cs, To: evmA, From: 1, ID: -1}, true, 1},
		{"withdrawal elsewhere", BridgeOp{Kind: KindBridgeWithdraw, Net: 95 * cs, Spend: 96 * cs, To: "0x" + strings.Repeat("1", 40), ID: -1}, false, -1},
	} {
		found, err := c.op.find(context.Background(), f.bridge(addr(3)))
		if err != nil || found != c.found || c.op.ID != c.id {
			t.Errorf("%s: found %v, id %d, %v", c.name, found, c.op.ID, err)
		}
	}
	op := BridgeOp{Kind: "something else"}
	if _, err := op.find(context.Background(), f.bridge(addr(3))); err == nil {
		t.Error("an unknown kind was judged")
	}
}

func TestBridgeJudge(t *testing.T) {
	sent := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	op := func() *BridgeOp { return &BridgeOp{Created: sent, Outcome: OutcomeUnknown} }

	o := op()
	o.judge(false, chainView{head: sent.Add(10 * time.Second), recorded: true})
	if o.Outcome != OutcomeUnknown || o.InBlock.IsZero() {
		t.Errorf("in a block is not an outcome: %+v", o)
	}
	o.judge(false, chainView{head: sent.Add(10*time.Second + refusedAfter - time.Second), recorded: true})
	if o.Outcome != OutcomeUnknown {
		t.Error("refused too early")
	}
	o.judge(false, chainView{head: sent.Add(10*time.Second + refusedAfter)}) // the node's list no longer reaches it
	if o.Outcome != OutcomeRefused {
		t.Error("not refused")
	}
	o = op()
	o.judge(false, chainView{head: sent.Add(notRecordedAfter - time.Second), absent: true})
	if o.Outcome != OutcomeUnknown {
		t.Error("not recorded too early")
	}
	o.judge(false, chainView{head: sent.Add(24 * time.Hour)}) // neither seen nor surely absent
	if o.Outcome != OutcomeUnknown {
		t.Error("decided without knowing")
	}
	o.judge(false, chainView{head: sent.Add(notRecordedAfter), absent: true})
	if o.Outcome != OutcomeNotRecorded {
		t.Error("still unknown")
	}
	o = op()
	if o.judge(true, chainView{head: sent}); o.Outcome != OutcomeDone {
		t.Error("the state shows it")
	}
}

func TestBridgeJournal(t *testing.T) {
	w := &Wallet{DataDir: t.TempDir()}
	p := &SendPlan{Kind: KindBridgeBuy, From: addr(3), InnerID: 12, Bridge: &BridgePlan{Spend: 100 * bridge.One, Net: 99_900_000, Price: 12_000, From: 7}}
	if ops, err := w.BridgeOps(addr(3), addr(2)); ops != nil || err != nil {
		t.Fatal(ops, err)
	}
	for range 2 { // the same plan twice: two entries
		if err := w.newOp(p, addr(2)).save(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Millisecond)
	}
	ops, err := w.BridgeOps(addr(3), addr(2))
	if err != nil || len(ops) != 2 || !ops[0].Created.After(ops[1].Created) {
		t.Fatal(ops, err)
	}
	if o := ops[0]; o.Outcome != OutcomeUnknown || o.ID != -1 || o.InnerID != 12 || o.Net != 99_900_000 || o.From != 7 || !o.InBlock.IsZero() {
		t.Errorf("%+v", o)
	}
	if other, err := w.BridgeOps(addr(3), addr(9)); err != nil || len(other) != 0 {
		t.Error("operations of another bridge", other, err)
	}
	// a damaged entry may be an operation without outcome: never skipped
	if err := os.WriteFile(filepath.Join(w.bridgeDir(addr(3)), "x.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.BridgeOps(addr(3), addr(2)); err == nil {
		t.Error("a damaged entry was skipped")
	}
	if _, err := w.Send(context.Background(), p, nil, 0); !errors.Is(err, errBridgePlan) {
		t.Error("sent without the journal", err)
	}
	if _, _, err := w.SendBridge(context.Background(), &SendPlan{}, nil, 0); err == nil {
		t.Error("a plan of something else")
	}
}

func TestBridgeBuyStage(t *testing.T) {
	f := &fakeBridge{text: map[string]string{"getCreditApplied": "", "getCredit": creditLine(5, 0, 3, 1000, 0, 1000)}}
	stage := func(want BuyStage) {
		t.Helper()
		if s, _, err := f.bridge(addr(3)).Buy(context.Background(), 5); s != want || err != nil {
			t.Errorf("stage %d, want %d, %v", s, want, err)
		}
	}
	stage(BuyWaiting)
	f.text["getCreditApplied"] = "0.001000|0.000900|10|12"
	stage(BuyApplied)
	f.text["getCredit"] = creditLine(5, 0, 3, 1000, 0, 0)
	stage(BuyFinished)
	f.text["getCredit"], f.text["getCreditApplied"] = "", ""
	stage(BuyFinished)
}

func TestBridgeMaxFee(t *testing.T) {
	// what the relayer signs too; below 0.03 CS the node may refuse
	if s := BridgeMaxFee.Amount().Fixed(3); s != "0.100" {
		t.Error(s)
	}
	if BridgeMaxFee.Amount().Cmp(tx.MaxFee.Amount()) >= 0 {
		t.Error("not below the wallet's usual max fee")
	}
}
