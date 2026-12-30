package tui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CreditsCommunity/wallet/internal/bridge"
	"github.com/CreditsCommunity/wallet/internal/config"
	"github.com/CreditsCommunity/wallet/internal/keys"
	"github.com/CreditsCommunity/wallet/internal/wallet"
)

const polygon = "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed"

func pressKey(k string) tea.KeyMsg {
	switch k {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "pgdown":
		return tea.KeyMsg{Type: tea.KeyPgDown}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
}

// bridgeModel is a model with the bridge's screen open and its first reading under way.
func bridgeModel(t *testing.T) (*model, *bridgeScreen, *clock) {
	t.Helper()
	w := wallet.New(config.Default(), config.Profile{Name: "local", Address: "127.0.0.1:1", Network: config.Mainnet}, t.TempDir())
	m := newModel(w)
	c := &clock{t: time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)}
	m.now = c.now
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	f := &keys.File{Name: "main", Public: "u6PJ8DtQuPFnfmwHbGFULQ4u4EgjDiyYKjVEsynXq2w"}
	m.Update(accountsMsg{files: []*keys.File{f}})
	m.unlocked = &wallet.Unlocked{Account: f}
	m.Update(balanceMsg("main"))
	if v := m.View(); !strings.Contains(v, "[x] bridge") {
		t.Errorf("main screen without the bridge:\n%s", v)
	}
	if m.Update(pressKey("x")); m.screen == nil {
		t.Fatal("x opens nothing")
	}
	return m, m.screen.(*bridgeScreen), c
}

func openStatus() bridge.Status {
	return bridge.Status{State: bridge.TokenState{Normal: true}, PauseKnown: true, Band: bridge.Band{Day: 20450, Ref: 10_000, Floor: 9_500, Ceil: 12_000}}
}

// reading is a view with offers of others and of the account (mine of them).
func reading(s *bridgeScreen, others, mine, buys int) *wallet.BridgeNow {
	pub, _ := s.account.PublicKey()
	book := bridge.Book{Complete: true}
	add := func(id int, owner []byte, price bridge.Units) {
		book.Asks = append(book.Asks, bridge.Ask{ID: int64(id), Owner: owner, Price: price, CS: 12_345_678*bridge.One + 123_456})
	}
	add(1, bytes.Repeat([]byte{7}, 32), 9_000) // below the range: nobody can buy it today
	for i := range others {
		add(100+i, bytes.Repeat([]byte{7}, 32), 9_800)
	}
	for i := range mine {
		add(1000+i, pub, bridge.Units(11_990+i))
	}
	v := &wallet.BridgeView{Status: openStatus(), Balance: 250 * bridge.One, Claimable: 1020*bridge.One + 500_000, Book: book, Mine: book.Of(pub),
		Market: &bridge.Market{LastPrice: 10_100}, Bought: map[int64]bool{977: true}}
	for i := range buys {
		v.Buys = append(v.Buys, bridge.Credit{ID: int64(977 + i), Amount: 100 * bridge.One})
	}
	return &wallet.BridgeNow{View: v, ClaimPage: "https://claim.example"}
}

func operation(k wallet.Kind, o wallet.BridgeOutcome) *wallet.BridgeOp {
	return &wallet.BridgeOp{Kind: k, Outcome: o, ID: 12, CS: 50 * bridge.One, Price: 10_000, Net: 99 * bridge.One, To: polygon, Created: time.Now(), Note: "x\x1b[2J"}
}

func TestBridgeScreenFits80x24(t *testing.T) {
	m, s, _ := bridgeModel(t)
	fits(t, "reading", m.View())
	give := func(n *wallet.BridgeNow, err error) string {
		s.load(m)
		m.Update(bridgeMsg{s, s.seq, n, err})
		return m.View()
	}
	v := give(nil, bridge.ErrNotAvailable)
	fits(t, "not available", v)
	if !strings.Contains(v, "not available") || strings.Contains(v, "[s] sell") {
		t.Errorf("a network without the bridge:\n%s", v)
	}

	for _, c := range [][3]int{{0, 0, 0}, {30, 0, 0}, {0, 20, 0}, {30, 20, 8}, {1, 1, 1}} {
		n := reading(s, c[0], c[1], c[2])
		n.Ops = []*wallet.BridgeOp{operation(wallet.KindBridgeWithdraw, wallet.OutcomeDone), operation(wallet.KindBridgeBuy, wallet.OutcomeUnknown), operation(wallet.KindBridgeSell, wallet.OutcomeUnknown)}
		v = give(n, nil)
		fits(t, fmt.Sprint("bridge ", c), v)
		for _, want := range []string{"250 csUSDC", "1,020.5 CS", "0.0095 to 0.012", "7-day average none", "Lowest offers", "My offers", "Last operation", "[Esc] back"} {
			if !strings.Contains(v, want) {
				t.Errorf("%v: missing %q:\n%s", c, want, v)
			}
		}
		if strings.Contains(v, "0.009000") {
			t.Errorf("an offer below the day's range is shown as the lowest:\n%s", v)
		}
		// down to the last offer of the account: always in sight, and chosen
		for range c[1] {
			m.Update(pressKey("down"))
		}
		if last := fmt.Sprintf("> %d", 1000+c[1]-1); c[1] > 0 && !strings.Contains(m.View(), last) {
			t.Errorf("%v: %s is not in sight:\n%s", c, last, m.View())
		}
	}
	if !strings.Contains(v, "buy 977  100 csUSDC  bought: the CS arrive in a minute or two") {
		t.Errorf("a buy carried out:\n%s", v)
	}
	// a failed refresh keeps what was read, and says so
	if v = give(nil, errors.New("timeout \x1b[2J")); !strings.Contains(v, "not refreshed: timeout") || !strings.Contains(v, "250 csUSDC") {
		t.Errorf("a failed refresh:\n%s", v)
	}
	fits(t, "not refreshed", v)

	// the operations in full
	n := reading(s, 1, 1, 0)
	for i := range 30 {
		n.Ops = append(n.Ops, operation([]wallet.Kind{wallet.KindBridgeWithdraw, wallet.KindBridgeSell}[i%2],
			[]wallet.BridgeOutcome{wallet.OutcomeDone, wallet.OutcomeUnknown, wallet.OutcomeRefused, wallet.OutcomeNotRecorded}[i%4]))
	}
	give(n, nil)
	m.Update(pressKey("h"))
	v = m.View()
	fits(t, "operations", v)
	if !strings.Contains(v, "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed") || !strings.Contains(v, "https://claim.example") {
		t.Errorf("operations:\n%s", v)
	}
	for range 20 {
		m.Update(pressKey("pgdown"))
		fits(t, "operations scrolled", m.View())
	}
	if m.Update(pressKey("esc")); s.ops || m.screen != s {
		t.Error("Esc does not go back to the bridge's screen")
	}
}

// Only what the bridge takes now is offered, and a key pressed all the same says why not.
func TestBridgeScreenClosed(t *testing.T) {
	m, s, _ := bridgeModel(t)
	for _, c := range []struct {
		name          string
		change        func(*bridge.Status)
		offered       string // keys
		refused, says string
	}{
		{"open", func(*bridge.Status) {}, "sbxcw", "", "Bridge      open"},
		{"blocked", func(s *bridge.Status) { s.State.Blocked = true }, "xcw", "sb", "BLOCKED"},
		{"single pause", func(s *bridge.Status) { s.Pause = bridge.SinglePause }, "sxcw", "b", "PARTLY PAUSED"},
		{"full pause", func(s *bridge.Status) { s.Pause = bridge.FullPause }, "sxc", "bw", "PAUSED"},
		{"pause unknown", func(s *bridge.Status) { s.PauseKnown = false }, "sxc", "bw", "could not read whether it is paused"},
		{"not started", func(s *bridge.Status) { *s = bridge.Status{PauseKnown: true, Band: bridge.Band{Day: -1}} }, "xc", "sbw", "not started yet"},
	} {
		n := reading(s, 2, 1, 0)
		c.change(&n.View.Status)
		s.load(m)
		m.Update(bridgeMsg{s, s.seq, n, nil})
		v := m.View()
		fits(t, c.name, v)
		if !strings.Contains(v, c.says) {
			t.Errorf("%s: missing %q:\n%s", c.name, c.says, v)
		}
		for _, k := range c.offered {
			if !strings.Contains(v, "["+string(k)+"]") {
				t.Errorf("%s: %c is not offered:\n%s", c.name, k, v)
			}
		}
		for _, k := range c.refused {
			if strings.Contains(v, "["+string(k)+"]") {
				t.Errorf("%s: %c is offered:\n%s", c.name, k, v)
			}
			m.Update(pressKey(string(k)))
			if m.screen != s || s.note == "" {
				t.Fatalf("%s: %c opened something, or says nothing", c.name, k)
			}
			fits(t, c.name+" refused", m.View())
		}
	}
	n := reading(s, 2, 0, 0)
	n.View.Claimable = 0
	s.load(m)
	m.Update(bridgeMsg{s, s.seq, n, nil})
	for _, k := range []string{"x", "c"} {
		if m.Update(pressKey(k)); m.screen != s || s.note == "" {
			t.Fatalf("%s with nothing to do", k)
		}
	}
}

// The contracts are read at most every 30 seconds, never while an action is open, and an answer that
// comes late (another screen, another account, locked) is dropped.
func TestBridgeScreenReadings(t *testing.T) {
	m, s, c := bridgeModel(t)
	seq := s.seq
	m.Update(bridgeMsg{s, seq, reading(s, 1, 2, 0), nil})
	c.add(10 * time.Second)
	if m.Update(tickMsg{}); s.seq != seq {
		t.Error("read again after 10 seconds")
	}
	c.add(20 * time.Second)
	if m.Update(tickMsg{}); s.seq != seq+1 || s.cancel == nil {
		t.Error("not read again after 30 seconds")
	}
	late := bridgeMsg{s, s.seq, reading(s, 5, 0, 0), nil}
	m.Update(pressKey("s"))
	if _, ok := m.screen.(*sendScreen); !ok || s.cancel != nil {
		t.Fatal("s does not open the offer, or the reading goes on under it")
	}
	fits(t, "offer", m.View())
	m.Update(late)
	c.add(time.Minute)
	m.Update(tickMsg{})
	if s.cancel != nil {
		t.Error("read under an open action")
	}
	m.Update(pressKey("esc"))
	if m.screen != s || s.cancel == nil {
		t.Error("Esc does not go back to the bridge and read it again")
	}
	m.Update(late)
	if len(s.now.View.Mine) != 2 {
		t.Error("a late answer was taken")
	}
	// the chosen offer stays the same when one before it goes
	n := reading(s, 1, 2, 0)
	m.Update(bridgeMsg{s, s.seq, n, nil})
	m.Update(pressKey("down"))
	n = reading(s, 1, 2, 0)
	n.View.Mine = n.View.Mine[1:]
	s.load(m)
	m.Update(bridgeMsg{s, s.seq, n, nil})
	if a := s.selected(); a == nil || a.ID != 1001 {
		t.Errorf("chosen: %+v", a)
	}
	s.load(m)
	m.lockAccount("", "")
	if s.cancel != nil {
		t.Error("the reading goes on after the lock")
	}
}

func TestBridgeForms(t *testing.T) {
	m, s, _ := bridgeModel(t)
	m.Update(bridgeMsg{s, s.seq, reading(s, 1, 1, 0), nil})
	for k, want := range map[string]string{"s": "0.0095 to 0.012 today", "b": "write any", "w": "never an exchange's deposit address"} {
		m.screen = s
		m.Update(pressKey(k))
		v := m.View()
		fits(t, "form "+k, v)
		if !strings.Contains(v, want) || strings.Contains(v, "not an address yet") {
			t.Errorf("%s: missing %q:\n%s", k, want, v)
		}
		if f := m.screen.(*sendScreen); k == "b" && f.fields.value(1) != "0.012" {
			t.Errorf("the highest price starts at %q", f.fields.value(1))
		} else if k == "w" {
			f.fields.inputs[1].SetValue("0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAeD") // wrong checksum
			if !strings.Contains(m.View(), "not a Polygon address yet") {
				t.Error("a wrong checksum passes")
			}
			f.fields.inputs[1].SetValue(polygon)
			if v := m.View(); !strings.Contains(v, "✓ address") {
				t.Errorf("a right address:\n%s", v)
			}
		}
	}
	// an emptied highest price is not a price
	if _, err := prepareBridge(context.Background(), m.w, wallet.KindBridgeBuy, "main", "10", ""); err == nil || !strings.Contains(err.Error(), "or any") {
		t.Error(err)
	}
}

// Every review says what it must, whole, and every outcome its own.
func TestBridgeReviewsAndOutcomes(t *testing.T) {
	m, s, _ := bridgeModel(t)
	pub, _ := s.account.PublicKey()
	warnings := []string{"With the offers open now NOTHING would be bought, and the fee would be lost.",
		"The wallet could not read how much can still be bought today: if the 24-hour limit is reached, nothing is bought and the fee is lost."}
	for kind, c := range map[wallet.Kind]struct {
		b    wallet.BridgePlan
		want []string
	}{
		wallet.KindBridgeSell:    {wallet.BridgePlan{CS: 1000 * bridge.One, Price: 10_500}, []string{"1,000 CS at 0.0105 csUSDC", "10.5 csUSDC if all is bought", "or never find a buyer"}},
		wallet.KindBridgeCancel:  {wallet.BridgePlan{CS: 1000 * bridge.One, Ask: 1842}, []string{"1842: about 1,000 CS come back"}},
		wallet.KindBridgeCollect: {wallet.BridgePlan{CS: 7 * bridge.One}, []string{"7 CS, to this account", "by themselves, usually in a minute or two", "after about 30 days"}},
		wallet.KindBridgeBuy: {wallet.BridgePlan{Spend: 100 * bridge.One, Fee: 100_000, Estimate: &bridge.Estimate{CS: 9_000 * bridge.One, Spent: 90 * bridge.One, Back: 9_900_000}},
			[]string{"ANY price", "0.1 csUSDC, paid even if nothing is bought", "9,000 CS at 0.01 on average", "9.9 csUSDC come back"}},
		wallet.KindBridgeWithdraw: {wallet.BridgePlan{Spend: 100 * bridge.One, Fee: 500_000, Net: 99_500_000, To: polygon},
			[]string{"cannot be undone", "99.5 USDC", "The relayers send the USDC to that address", "24 hours or longer", "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed", "some POL"}},
	} {
		c.b.Warnings, c.b.ClaimPage = warnings, "https://claim.example"
		p := &wallet.SendPlan{Kind: kind, Account: "main", From: pub, To: pub, InnerID: 7, Network: config.Mainnet, MaxFee: wallet.BridgeMaxFee, Bridge: &c.b,
			NetworkCheck: wallet.NetworkCheck{Why: "its diagnostic API 127.0.0.1:9088 does not answer"}}
		r := &sendScreen{kind: kind, account: s.account, parent: s, plan: p, step: sendReview, confirm: newForm("Confirm")}
		m.screen = r
		all := ""
		for range 6 {
			v := m.View()
			fits(t, string(kind), v)
			all += v
			m.Update(pressKey("pgdown"))
		}
		if !r.seenEnd || !strings.Contains(all, "WARNING") || !strings.Contains(all, "0.099609375 CS signed") || !strings.Contains(all, keys.Address(pub)) {
			t.Errorf("%s review:\n%s", kind, all)
		}
		for _, want := range c.want {
			if !strings.Contains(flat(all), want) {
				t.Errorf("%s: missing %q:\n%s", kind, want, all)
			}
		}
		for o, mark := range map[wallet.BridgeOutcome]string{wallet.OutcomeDone: "✓", wallet.OutcomeUnknown: "do not repeat it", wallet.OutcomeRefused: "✗", wallet.OutcomeNotRecorded: "in no block"} {
			r.step = sendSending
			m.Update(sentMsg{op: operation(kind, o), res: wallet.SendResult{InnerID: 7, Block: 1234}})
			v := m.View()
			fits(t, string(kind)+" "+string(o), v)
			if !strings.Contains(flat(v), mark) || (o != wallet.OutcomeDone && strings.Contains(v, "✓")) {
				t.Errorf("%s %s:\n%s", kind, o, v)
			}
			if page := strings.Contains(v, "https://claim.example"); page != (o == wallet.OutcomeDone && kind == wallet.KindBridgeWithdraw) {
				t.Errorf("%s %s: claim page %v", kind, o, page)
			}
		}
	}
}

// A review read to its end does not count for the next one: that one is read again before signing.
func TestNewReviewIsReadAgain(t *testing.T) {
	m, s, _ := bridgeModel(t)
	m.Update(bridgeMsg{s, s.seq, reading(s, 1, 1, 0), nil})
	m.Update(pressKey("b"))
	r := m.screen.(*sendScreen)
	pub, _ := s.account.PublicKey()
	plan := func(warnings ...string) preparedMsg {
		return preparedMsg{plan: &wallet.SendPlan{Kind: wallet.KindBridgeBuy, Account: "main", From: pub, To: pub, Network: config.Mainnet, MaxFee: wallet.BridgeMaxFee,
			Prepared: time.Now(), Bridge: &wallet.BridgePlan{Spend: 10 * bridge.One, Estimate: &bridge.Estimate{}, Warnings: warnings}}}
	}
	r.step = sendPreparing
	m.Update(plan("short"))
	for range 5 {
		m.View()
		m.Update(pressKey("pgdown"))
	}
	if m.View(); !r.seenEnd {
		t.Fatal("the first review was not read to its end")
	}
	m.Update(pressKey("esc"))
	r.step = sendPreparing
	m.Update(plan(strings.Repeat("a long warning ", 60)))
	m.View()
	r.confirm.inputs[0].SetValue("send")
	if m.Update(pressKey("enter")); r.step != sendReview || r.err == nil || r.scroll != 0 {
		t.Fatalf("signed a new review that was not read: step %d, %v", r.step, r.err)
	}
}
