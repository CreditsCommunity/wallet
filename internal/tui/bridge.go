package tui

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/CreditsCommunity/wallet/internal/bridge"
	"github.com/CreditsCommunity/wallet/internal/keys"
	"github.com/CreditsCommunity/wallet/internal/wallet"
)

// bridgeRefresh is how often the bridge's screen reads the contracts by itself.
const bridgeRefresh = 30 * time.Second

// bridgeScreen shows the USDC bridge as the account sees it (spec 5.7): the day's prices, the
// lowest offers, the account's own, what is in progress. The five actions open a sendScreen, which
// returns here. Everything shown is read with free getters.
type bridgeScreen struct {
	account *keys.File
	now     *wallet.BridgeNow // the last good reading
	err     error             // why the last reading failed
	note    string            // why a key did nothing
	sel     int               // the account's offer chosen
	ops     bool              // the list of the operations is shown
	opsTop  int               // its first line shown

	seq    int       // counts the readings: the answer of an older one is dropped
	asked  time.Time // when the last one started
	cancel context.CancelFunc
}

type bridgeMsg struct {
	of  *bridgeScreen
	seq int
	now *wallet.BridgeNow
	err error
}

func newBridgeScreen(f *keys.File) *bridgeScreen { return &bridgeScreen{account: f} }

func (s *bridgeScreen) title() string { return "Bridge  " + s.account.Name }

func (s *bridgeScreen) load(m *model) tea.Cmd {
	s.stop()
	ctx, cancel := context.WithTimeout(context.Background(), 2*callTimeout)
	s.seq++
	s.asked, s.cancel = m.now(), cancel
	seq := s.seq
	return func() tea.Msg {
		defer cancel()
		pub, err := s.account.PublicKey()
		if err != nil {
			return bridgeMsg{of: s, seq: seq, err: err}
		}
		now, err := m.w.BridgeNow(ctx, pub)
		return bridgeMsg{s, seq, now, err}
	}
}

// stop ends a reading under way. It also looks for the operations in the journal, which a send
// writes: the two never run together.
func (s *bridgeScreen) stop() {
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
		s.seq++
	}
}

func (s *bridgeScreen) close(*model) { s.stop() }

// refresh reads again when the last reading is old enough.
func (s *bridgeScreen) refresh(m *model) tea.Cmd {
	if s.cancel != nil || m.now().Sub(s.asked) < bridgeRefresh {
		return nil
	}
	return s.load(m)
}

func (s *bridgeScreen) selected() *bridge.Ask {
	if s.now != nil && s.sel < len(s.now.View.Mine) {
		return &s.now.View.Mine[s.sel]
	}
	return nil
}

func (s *bridgeScreen) update(m *model, msg tea.Msg) tea.Cmd {
	if msg, ok := msg.(bridgeMsg); ok {
		if msg.of != s || msg.seq != s.seq {
			return nil
		}
		s.cancel = nil
		if s.err = msg.err; s.err == nil {
			var id int64 = -1
			if a := s.selected(); a != nil {
				id = a.ID
			}
			s.now = msg.now
			// the same offer stays chosen when others come and go
			mine := s.now.View.Mine
			if i := slices.IndexFunc(mine, func(a bridge.Ask) bool { return a.ID == id }); i >= 0 {
				s.sel = i
			}
			s.sel = min(s.sel, max(len(mine)-1, 0))
		}
		return nil
	}
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}
	s.note = ""
	key := k.String()
	if s.ops {
		switch key {
		case "up", "k":
			s.opsTop--
		case "down", "j":
			s.opsTop++
		case "pgup":
			s.opsTop -= max(m.height-6, 1)
		case "pgdown":
			s.opsTop += max(m.height-6, 1)
		case "esc", "q", "h":
			s.ops = false
		}
		return nil
	}
	switch key {
	case "esc", "q":
		s.stop()
		return m.back(m.refreshCurrent())
	case "r":
		if s.cancel == nil {
			return s.load(m)
		}
		return nil
	}
	if s.now == nil {
		return nil // nothing is offered before the bridge was read
	}
	v := s.now.View
	switch key {
	case "up", "k":
		s.sel = max(s.sel-1, 0)
	case "down", "j":
		s.sel = min(s.sel+1, max(len(v.Mine)-1, 0))
	case "h":
		s.ops, s.opsTop = true, 0
	case "s":
		if s.open(v.Status.SellOpen()) {
			m.screen = newBridgeForm(s, wallet.KindBridgeSell)
		}
	case "b":
		if s.open(v.Status.BuyOpen()) {
			m.screen = newBridgeForm(s, wallet.KindBridgeBuy)
		}
	case "w":
		if s.open(v.Status.WithdrawOpen()) {
			m.screen = newBridgeForm(s, wallet.KindBridgeWithdraw)
		}
	case "x":
		a := s.selected()
		if a == nil {
			s.note = "this account has no open offer to cancel"
			return nil
		}
		s.stop()
		id := strconv.FormatInt(a.ID, 10)
		next, cmd := newPlannedScreen(m, wallet.KindBridgeCancel, s.account, s, func(ctx context.Context) (*wallet.SendPlan, error) {
			return m.w.PrepareBridgeCancel(ctx, s.account.Name, id)
		}, nil)
		m.screen = next
		return cmd
	case "c":
		if s.open(bridge.CheckCollect(v.Claimable)) {
			next, cmd := newPlannedScreen(m, wallet.KindBridgeCollect, s.account, s, func(ctx context.Context) (*wallet.SendPlan, error) {
				return m.w.PrepareBridgeCollect(ctx, s.account.Name)
			}, nil)
			m.screen = next
			return cmd
		}
	}
	return nil
}

// open tells whether an action can start, and notes why not.
func (s *bridgeScreen) open(err error) bool {
	if err != nil {
		s.note = err.Error()
		return false
	}
	s.stop()
	return true
}

// newBridgeForm is the sendScreen of an action with fields.
func newBridgeForm(s *bridgeScreen, kind wallet.Kind) *sendScreen {
	band := s.now.View.Status.Band
	n := &sendScreen{kind: kind, account: s.account, parent: s}
	switch kind {
	case wallet.KindBridgeSell:
		n.fields = newForm("CS", "Price")
		n.fields.inputs[0].Placeholder = "CS to sell, at least " + bridge.MinAsk.String()
		n.fields.inputs[1].Placeholder = fmt.Sprintf("csUSDC for one CS, %s to %s today", band.Floor, band.Ceil)
		n.hint = "The CS leave the account at once and come back if you cancel the offer."
	case wallet.KindBridgeBuy:
		n.fields = newForm("csUSDC", "Max price")
		n.fields.inputs[0].Placeholder = "csUSDC to spend, the bridge's fee included"
		n.fields.inputs[1].Placeholder = "csUSDC for one CS, or any"
		n.fields.inputs[1].SetValue(band.Ceil.String())
		n.hint = "Max price starts at today's upper limit; write any for no limit of your own."
	case wallet.KindBridgeWithdraw:
		n.fields = newForm("csUSDC", "Polygon")
		n.fields.inputs[0].Placeholder = "csUSDC to move, the bridge's fee included"
		n.fields.inputs[1].Placeholder = "0x… address that will collect the USDC"
		n.hint = "Use the address of your own wallet, never an exchange's deposit address:\nthe USDC are collected with that wallet, on the bridge's page."
	}
	return n
}

// prepareBridge checks an action with fields.
func prepareBridge(ctx context.Context, w *wallet.Wallet, kind wallet.Kind, account, first, second string) (*wallet.SendPlan, error) {
	switch kind {
	case wallet.KindBridgeSell:
		return w.PrepareBridgeSell(ctx, account, first, second)
	case wallet.KindBridgeBuy:
		if second == "" {
			return nil, fmt.Errorf("give the highest price, or any")
		}
		return w.PrepareBridgeBuy(ctx, account, first, second)
	case wallet.KindBridgeWithdraw:
		return w.PrepareBridgeWithdraw(ctx, account, first, second)
	}
	return nil, fmt.Errorf("%s has no form", kind)
}

func grouped(u bridge.Units) string { return u.Amount().Grouped() }

// ---- views -------------------------------------------------------------------------------------

func (s *bridgeScreen) view(m *model) string {
	if s.ops {
		return s.opsView(m)
	}
	var b strings.Builder
	cs := "…"
	if x, ok := m.balances[s.account.Name]; ok {
		cs = x.CS.Grouped() + " CS"
	}
	line := func(st lipgloss.Style, text string) { b.WriteString(st.Render(truncate(text, m.width)) + "\n") }
	plain := lipgloss.NewStyle()
	line(plain, fmt.Sprintf("Account     %s   %s", s.account.Name, cs))
	if s.now == nil {
		if s.err != nil {
			b.WriteString("\n" + stBad.Render(ansi.Wordwrap(oneLine(s.err.Error()), max(m.width-2, 10), "")) + "\n")
		} else {
			b.WriteString("\n" + stDim.Render("reading the bridge's contracts…") + "\n")
		}
		b.WriteString("\n" + keyHelp("r", "refresh", "Esc", "back"))
		return b.String()
	}

	v := s.now.View
	st := v.Status
	collect := grouped(v.Claimable) + " CS"
	if v.Claimable >= bridge.MinCollect {
		collect = stOK.Render(collect)
	}
	b.WriteString(truncate(fmt.Sprintf("On bridge   %s csUSDC   to collect %s", grouped(v.Balance), collect), m.width) + "\n")
	word, text := st.Describe()
	if word == "not_started" {
		line(plain, "Prices      none yet")
	} else {
		line(plain, fmt.Sprintf("Prices      %s to %s csUSDC for one CS today, reference %s", st.Band.Floor, st.Band.Ceil, st.Band.Ref))
	}
	line(plain, "Last price  "+marketText(v.Market))
	state := stWarn
	if word == "open" {
		state = stOK
	}
	b.WriteString("Bridge      " + state.Render(truncate(text, m.width-12)) + "\n\n")

	// what stands below the offers comes first: the offers take the lines left
	var below []string
	if len(v.Buys) > 0 {
		below = append(below, stTitle.Render("In progress"))
		for i, x := range v.Buys {
			if i == 2 && len(v.Buys) > 3 {
				below = append(below, stDim.Render(fmt.Sprintf("  and %d more buys", len(v.Buys)-i)))
				break
			}
			how := "waiting for the relayers"
			if v.Bought[x.ID] {
				how = "bought: [c] collects the CS"
			}
			below = append(below, truncate(fmt.Sprintf("  buy %d  %s csUSDC  %s", x.ID, grouped(x.Amount), how), m.width))
		}
	}
	if len(s.now.Ops) > 0 {
		below = append(below, s.lastOps(m.width)...)
	}
	switch {
	case s.err != nil:
		below = append(below, stBad.Render(truncate("not refreshed: "+oneLine(s.err.Error()), m.width)))
	case s.note != "":
		for _, l := range strings.Split(ansi.Wordwrap(oneLine(s.note), max(m.width-2, 10), ""), "\n") {
			below = append(below, stWarn.Render(l))
		}
	}

	low := buyable(v)
	rest := max(m.height-1-6-2-3-len(below), 2) // the body less the lines above, two titles, the keys, below
	mineRows := min(len(v.Mine), max(rest/2, 1))
	lowRows := min(len(low), max(rest-max(mineRows, 1), 1))
	mineRows = min(len(v.Mine), max(rest-max(lowRows, 1), 1))

	title := "Lowest offers"
	if !v.Book.Complete {
		title += " (not all could be read)"
	}
	b.WriteString(stTitle.Render(fmt.Sprintf("%-32s", title)) + stDim.Render(fmt.Sprintf(" %5s %12s", "CS", "csUSDC each")) + "\n")
	if len(low) == 0 {
		b.WriteString(stDim.Render("  none at today's prices") + "\n")
	}
	pub, _ := s.account.PublicKey()
	for _, a := range low[:lowRows] {
		own := ""
		if a.Owner.Equal(pub) {
			own = "  yours"
		}
		b.WriteString(truncate(fmt.Sprintf("  %-10s %25s %12s%s", "", grouped(a.CS), a.Price.Contract(), own), m.width) + "\n")
	}
	b.WriteString(stTitle.Render("My offers"))
	if len(v.Mine) > mineRows {
		b.WriteString(stDim.Render(fmt.Sprintf("  %d, ↑/↓ to scroll", len(v.Mine))))
	}
	b.WriteString("\n")
	if len(v.Mine) == 0 {
		b.WriteString(stDim.Render("  none") + "\n")
	}
	first := max(0, min(s.sel-mineRows+1, len(v.Mine)-mineRows))
	for i := first; i < first+mineRows; i++ {
		a := v.Mine[i]
		wait := ""
		if word != "not_started" && (a.Price < st.Band.Floor || a.Price > st.Band.Ceil) {
			wait = "  waits: not in range"
		}
		row := truncate(fmt.Sprintf("%-10d %25s %12s%s", a.ID, grouped(a.CS), a.Price.Contract(), wait), m.width-2)
		if i == s.sel {
			b.WriteString(stSel.Render("> "+row) + "\n")
		} else {
			b.WriteString("  " + row + "\n")
		}
	}
	for _, l := range below {
		b.WriteString(l + "\n")
	}
	b.WriteString("\n" + s.keys())
	return b.String()
}

// keys offers only the actions the bridge takes now.
func (s *bridgeScreen) keys() string {
	v := s.now.View
	var first []string
	add := func(ok bool, key, what string) {
		if ok {
			first = append(first, key, what)
		}
	}
	add(v.Status.SellOpen() == nil, "s", "sell")
	add(v.Status.BuyOpen() == nil, "b", "buy")
	add(len(v.Mine) > 0, "x", "cancel offer")
	add(v.Claimable >= bridge.MinCollect, "c", "collect CS")
	add(v.Status.WithdrawOpen() == nil, "w", "to Polygon")
	second := keyHelp("h", "operations", "r", "refresh", "Esc", "back")
	if s.cancel != nil {
		second += stDim.Render("  reading…")
	}
	return keyHelp(first...) + "\n" + second
}

// lastOps is the newest operation and every other one without a known outcome, in a line each.
func (s *bridgeScreen) lastOps(width int) []string {
	var out []string
	for i, o := range s.now.Ops {
		if i > 0 && o.Outcome != wallet.OutcomeUnknown {
			continue
		}
		if len(out) == 2 {
			break
		}
		out = append(out, opStyle(o).Render(truncate(opTime(o)+"  "+o.Describe(), width)))
	}
	return append([]string{stTitle.Render("Last operation") + stDim.Render("  [h] all, in full")}, out...)
}

func opTime(o *wallet.BridgeOp) string { return o.Created.Local().Format("01-02 15:04") }

func opStyle(o *wallet.BridgeOp) lipgloss.Style {
	switch o.Outcome {
	case wallet.OutcomeDone:
		return stOK
	case wallet.OutcomeUnknown:
		return stWarn
	}
	return stBad
}

// opsView is the journal, every operation in full.
func (s *bridgeScreen) opsView(m *model) string {
	var lines []string
	withdrawals := false
	for _, o := range s.now.Ops {
		for i, l := range strings.Split(ansi.Wrap(o.Describe(), max(m.width-15, 10), ""), "\n") {
			when := opTime(o)
			if i > 0 {
				when = ""
			}
			lines = append(lines, fmt.Sprintf("%-11s  ", when)+opStyle(o).Render(l))
		}
		withdrawals = withdrawals || o.Kind == wallet.KindBridgeWithdraw
	}
	var b strings.Builder
	b.WriteString(stTitle.Render("Operations sent from this wallet") + "\n\n")
	if len(lines) == 0 {
		b.WriteString(stDim.Render("none") + "\n")
	}
	rows := max(m.height-8, 1)
	s.opsTop = max(0, min(s.opsTop, len(lines)-rows))
	for _, l := range lines[s.opsTop:min(s.opsTop+rows, len(lines))] {
		b.WriteString(l + "\n")
	}
	if withdrawals {
		b.WriteString("\n" + truncate("Withdrawals are collected at "+printable(s.now.ClaimPage), m.width) + "\n")
	}
	b.WriteString("\n" + keyHelp("↑/↓", "scroll", "Esc", "back"))
	return b.String()
}

// buyable is the offers a buy can reach today, lowest first.
func buyable(v *wallet.BridgeView) []bridge.Ask {
	var out []bridge.Ask
	for _, a := range v.Book.Asks {
		if a.Price >= v.Status.Band.Floor && a.Price <= v.Status.Band.Ceil {
			out = append(out, a)
		}
	}
	return out
}

func marketText(k *bridge.Market) string {
	if k == nil {
		return "could not be read"
	}
	or := func(u bridge.Units) string {
		if u == 0 {
			return "none"
		}
		return u.String()
	}
	return or(k.LastPrice) + "   7-day average " + or(k.Average)
}

// ---- the review and the outcome ------------------------------------------------------------------

// appendText adds a sentence, wrapped between words.
func appendText(rows [][2]string, label, text string, st lipgloss.Style) [][2]string {
	for i, l := range strings.Split(ansi.Wordwrap(text, reviewWidth, ""), "\n") {
		if i > 0 {
			label = ""
		}
		rows = append(rows, [2]string{label, st.Render(l)})
	}
	return rows
}

// bridgeLines is the bridge's part of the review: the warnings first.
func bridgeLines(p *wallet.SendPlan) [][2]string {
	b := p.Bridge
	var rows [][2]string
	add := func(label, value string) { rows = append(rows, [2]string{label, value}) }
	say := func(text string) { rows = appendText(rows, "", text, stDim) }
	for _, w := range b.Warnings {
		rows = appendText(rows, "WARNING", w, stBad)
	}
	switch p.Kind {
	case wallet.KindBridgeSell:
		add("Offer", fmt.Sprintf("%s CS at %s csUSDC for one CS", grouped(b.CS), b.Price))
		add("You get", fmt.Sprintf("%s csUSDC if all is bought", grouped(bridge.Value(b.CS, b.Price))))
		say("The CS leave the account now. The offer stays until it is bought or you cancel it: you may wait long, or never find a buyer. It also waits on days whose range leaves its price out.")
	case wallet.KindBridgeCancel:
		add("Offer", fmt.Sprintf("%d: about %s CS come back", b.Ask, grouped(b.CS)))
		say("What is bought before the cancel runs is sold.")
	case wallet.KindBridgeBuy:
		x := b.Estimate
		limit := "at most " + b.Price.String() + " csUSDC for one CS"
		if b.Price == 0 {
			limit = "at ANY price of today's range"
		}
		add("Spend", grouped(b.Spend)+" csUSDC, "+limit)
		add("Bridge fee", grouped(b.Fee)+" csUSDC, paid even if nothing is bought")
		add("Estimate", fmt.Sprintf("%s CS at %s on average", grouped(x.CS), x.Average()))
		add("", grouped(x.Back)+" csUSDC come back")
		say("Others can trade first: the offers and the day's room can change.")
	case wallet.KindBridgeCollect:
		add("Collect", grouped(b.CS)+" CS, to this account")
	case wallet.KindBridgeWithdraw:
		add("Spend", grouped(b.Spend)+" csUSDC, destroyed now: this cannot be undone")
		add("Bridge fee", grouped(b.Fee)+" csUSDC")
		add("Receive", grouped(b.Net)+" USDC, to collect on Polygon")
		add("To", highlightAddress(bridge.ShowEVM(b.To)))
		say("Collecting them takes the wallet of that address and some POL. They can wait 24 hours or longer in the bridge's queue.")
	}
	add("Contract", keys.Address(p.To))
	return rows
}

// bridgeDone is the outcome of an operation, as the contracts' state shows it.
func (s *sendScreen) bridgeDone() string {
	var b strings.Builder
	mark := map[wallet.BridgeOutcome]string{wallet.OutcomeDone: "✓ ", wallet.OutcomeUnknown: "? "}[s.op.Outcome]
	if mark == "" {
		mark = "✗ "
	}
	b.WriteString(opStyle(s.op).Render(ansi.Wrap(mark+s.op.Describe(), reviewWidth+10, "")) + "\n")
	if s.op.Outcome == wallet.OutcomeDone && s.op.Kind == wallet.KindBridgeWithdraw {
		b.WriteString("Collect the USDC at " + printable(s.plan.Bridge.ClaimPage) + "\n")
	}
	if s.result.Block > 0 {
		fmt.Fprintf(&b, "in block %s, inner id %d, fee %s CS\n", groupInt(s.result.Block), s.result.InnerID, s.result.Fee.String())
	}
	return b.String()
}
