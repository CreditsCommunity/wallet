package bridge

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/wallet/internal/keys"
)

// answers are what the bridge's contracts returned in its own tests (testdata: copied from the
// bridge repository, relayer/internal/contracts/testdata).
func answers(t *testing.T, file string) []string {
	t.Helper()
	f, err := os.Open("testdata/" + file + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []string
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		var l struct {
			Ret   *string
			Error string
		}
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatal(err)
		}
		if l.Ret != nil {
			out = append(out, *l.Ret)
		}
	}
	if len(out) == 0 {
		t.Fatalf("%s: no answers", file)
	}
	return out
}

func parser[T any](f func(string) (T, error)) func(string) error {
	return func(s string) error { _, err := f(s); return err }
}

var parsers = map[string]func(string) error{
	"token/balanceOf":           parser(ParseBalance),
	"token/getParams":           parser(ParseParams),
	"token/getState":            parser(ParseTokenState),
	"token/getPause":            parser(ParsePause),
	"token/getVaultView":        parser(ParseDailyCap),
	"token/getOpenCredits":      parser(ParseOpenCredits),
	"token/getCredit":           parser(ParseCredit),
	"token/getCreditsFrom":      parser(ParseCredits),
	"token/getBurn":             parser(ParseBurn),
	"token/getBurnsFrom":        parser(ParseBurns),
	"exchange/getAsk":           parser(ParseAsk),
	"exchange/getAsks":          parser(ParseAsks),
	"exchange/getAsksFrom":      parser(ParseAsks),
	"exchange/getBand":          parser(ParseBand),
	"exchange/getMarket":        parser(ParseMarket),
	"exchange/getBounds":        parser(ParseClaims),
	"exchange/getClaims":        parser(ParseClaimList),
	"exchange/getCreditWindow":  parser(ParseWindow),
	"exchange/getCsClaimable":   parser(ParseBalance),
	"exchange/getCreditApplied": parser(ParseApplied),
}

func TestRealAnswers(t *testing.T) {
	for file, parse := range parsers {
		for _, a := range answers(t, file) {
			if err := parse(a); err != nil {
				t.Errorf("%s: %q: %v", file, a, err)
			}
		}
	}
}

// Every damaged form of a real answer is refused as ErrAnswer, never read as something else.
func TestDamagedAnswers(t *testing.T) {
	for file, parse := range parsers {
		for _, a := range answers(t, file) {
			if a == "" {
				continue
			}
			for _, bad := range []string{a + "|", a + "|0", "|" + a, " " + a, a + " ", "+" + a, "-" + a, "0" + a, a + "\n", a + "e3",
				a + "\x00", "Credits Node error: Failure: ", strings.Replace(a, ".", ",", 1) + "x", strings.Repeat("9", 40)} {
				if err := parse(bad); !errors.Is(err, ErrAnswer) {
					t.Errorf("%s: %q was read (%v)", file, bad, err)
				}
			}
		}
	}
}

func u(t *testing.T, s string) Units {
	t.Helper()
	if s == "0" {
		return 0
	}
	v, err := ParseUnits(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestUnits(t *testing.T) {
	for in, want := range map[string]string{"1": "1", "0.000001": "0.000001", "12.500000000": "12.5", "0010.10": "10.1", "9000000000000": "9000000000000"} {
		if got := u(t, in); got.String() != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
	for _, bad := range []string{"", "0", "0.0000001", "1.0000001", "-1", "+1", "1e3", "1,5", ".", "9223372036855", "99999999999999999999"} {
		if v, err := ParseUnits(bad); err == nil {
			t.Errorf("%q read as %s", bad, v)
		}
	}
	if s := Units(10500).Contract(); s != "0.010500" {
		t.Error(s)
	}
	if s := Units(12_500_000).Amount().String(); s != "12.5" {
		t.Error(s)
	}
}

func TestValues(t *testing.T) {
	p, _ := ParseParams("0.200000|5.000000|0.001000|1000.000000|0.005000")
	if p != (Params{BridgeFee: 200_000, MinWithdrawal: 5 * One, SwapFeeRate: 1000, DelayThreshold: 1000 * One, BridgeFeeRate: 5000}) {
		t.Errorf("%+v", p)
	}
	if c, _ := ParseDailyCap("472222|0|0|20000000000|4000000000|0|0|0|1700000000000"); c != 4000*One {
		t.Error(c)
	}
	m, _ := ParseMarket("0.050000|0.047500|0.060000|19675|0.050000|0.000000")
	if m.Floor != 47_500 || m.Ceil != 60_000 || m.Day != 19675 || m.LastPrice != 50_000 || m.Average != 0 {
		t.Errorf("%+v", m)
	}
	if b, err := ParseBand("-1|0.000000|0.000000|0.000000"); err != nil || b.Day != -1 {
		t.Error(b, err)
	}
	for _, bad := range []string{"5|0.050000|0.060000|0.047500", "5|0.000000|0.000000|0.000000"} {
		if _, err := ParseBand(bad); err == nil {
			t.Errorf("%s was read", bad)
		}
	}
	if s, _ := ParseTokenState("3|1|1715818602000|5|6|1699999200000|0"); !s.Normal || !s.Blocked {
		t.Error(s)
	}
	if id, err := ParseAskID("ask 1842"); id != 1842 || err != nil {
		t.Error(id, err)
	}
	for _, bad := range []string{"", "1842", "ask", "ask ", "ask 01", "ask -1", "bid 3", "ask 3 "} {
		if _, err := ParseAskID(bad); err == nil {
			t.Errorf("%q was read", bad)
		}
	}
	if c, _ := ParseCredit("2|0|0xbd82aa29f41f9a2ea0118ae7f1a447c1ea6d42467c522b692836605aec247052|9950000|60000|1700000000000|0"); c == nil ||
		c.ID != 2 || c.Kind != CreditBuy || c.Amount != 9_950_000 || c.Price != 60_000 || c.Residual != 0 || c.Wallet[0] != 0xbd {
		t.Errorf("%+v", c)
	}
}

func TestPauseAt(t *testing.T) {
	p, err := ParsePause("2|1|0xa909bd5ec3d272ec87ab01bc7cbc5134cd489195f7bc028e760d5d3ba95fef53|0xc58ec6ad3289ef8be7c917d8417c834ad8764b831bb87b511e534b8a7463c321|1700777602000|1701036802000")
	if err != nil {
		t.Fatal(err)
	}
	end := time.UnixMilli(1701036802000)
	for at, want := range map[time.Time]PauseLevel{end.Add(-time.Millisecond): FullPause, end: SinglePause, end.Add(time.Hour): SinglePause} {
		if got := p.At(at); got != want {
			t.Errorf("%s: %d, want %d", at, got, want)
		}
	}
	if _, err := ParsePause("2|1|-1|-1|5|-1"); !errors.Is(err, ErrAnswer) {
		t.Error("a full pause without its end was read")
	}
}

func TestFees(t *testing.T) {
	p := Params{BridgeFee: 50_000, SwapFeeRate: 1000, BridgeFeeRate: 5000}
	for _, c := range []struct{ amount, swap, withdrawal Units }{
		{One, 50_000, 50_000},
		{50 * One, 50_000, 250_000},
		{50*One + 1, 50_001, 250_000}, // a swap fee rounds up, a withdrawal fee down
		{1000*One + 999, 1_000_001, 5_000_004},
		{200_000 * One, 200 * One, 1000 * One},
	} {
		if f := p.SwapFee(c.amount); f != c.swap {
			t.Errorf("swap fee of %s: %s, want %s", c.amount, f, c.swap)
		}
		if f := p.WithdrawalFee(c.amount, false); f != c.withdrawal {
			t.Errorf("withdrawal fee of %s: %s, want %s", c.amount, f, c.withdrawal)
		}
		if p.WithdrawalFee(c.amount, true) != 0 {
			t.Error("a fee while blocked")
		}
	}
}

func wallet(b byte) ed25519.PublicKey { return bytes.Repeat([]byte{b}, 32) }

func ask(id int64, owner byte, price, cs Units) Ask {
	return Ask{ID: id, Owner: wallet(owner), Price: price, CS: cs}
}

func TestBook(t *testing.T) {
	// offer 3 moved to the next page while part of it was bought: it counts once, as last read
	b := NewBook([][]Ask{{ask(5, 1, 100, One), ask(3, 2, 200, 9*One)}, {ask(3, 2, 200, 4*One), ask(4, 1, 200, One)}}, true)
	if len(b.Asks) != 3 || b.Asks[0].ID != 5 || b.Asks[1].ID != 3 || b.Asks[1].CS != 4*One || b.Asks[2].ID != 4 {
		t.Errorf("%+v", b.Asks)
	}
	if mine := b.Of(wallet(1)); len(mine) != 2 {
		t.Errorf("%+v", mine)
	}
	a := keys.Address(wallet(1))
	if _, err := ParseAsks("1|" + a + "|0.050000|1.000000|1\n2|" + a + "|0.040000|1.000000|1"); !errors.Is(err, ErrAnswer) {
		t.Error("a page out of order was read")
	}
}

func TestEstimate(t *testing.T) {
	band := Band{Day: 1, Ref: 10_000, Floor: 9_500, Ceil: 12_000}
	p := Params{SwapFeeRate: 1000}
	me, fee := wallet(9), Units(100_000)
	book := NewBook([][]Ask{{
		ask(1, 1, 5_000, 1000*One), // below the floor: parked
		ask(2, 1, 9_500, 1000*One), // 9.5
		ask(3, 9, 10_000, 1000*One),
		ask(4, 1, 12_000, 100_000*One),
		ask(5, 1, 12_001, 1000*One), // above the ceiling
	}}, true)

	e := EstimateBuy(book, band, p, me, 100*One, 0, 0)
	// 99.9 - 9.5 - 10 = 80.4 at 0.012: 6,700 CS
	if e.Fee != fee || e.CS != 8700*One || e.Spent != 99_900_000 || e.Back != 0 || e.Fills != 3 || e.Own != 1000*One || e.Incomplete || e.Nothing {
		t.Errorf("%+v", e)
	}
	if e.Average() != 11_482 {
		t.Error(e.Average())
	}
	if e = EstimateBuy(book, band, p, me, 100*One, 10_000, 0); e.CS != 2000*One || e.Back != 80_400_000 || e.Spent+e.Back+e.Fee != 100*One {
		t.Errorf("highest price: %+v", e)
	}
	// nothing in range: all but the fee comes back
	if e = EstimateBuy(book, band, p, me, 100*One, 9_000, 0); !e.Nothing || e.CS != 0 || e.Back != 99_900_000 {
		t.Errorf("no offer: %+v", e)
	}
	// less than 1 CS counts only for a wallet with something to collect
	small := NewBook([][]Ask{{ask(1, 1, 10_000, One-1)}}, true)
	if e = EstimateBuy(small, band, p, me, 10*One, 0, 0); !e.Nothing || e.Spent != 0 {
		t.Errorf("below 1 CS: %+v", e)
	}
	if e = EstimateBuy(small, band, p, me, 10*One, 0, 1); e.Nothing || e.CS != One-1 || e.Spent != 10_000 {
		t.Errorf("below 1 CS with a claim: %+v", e)
	}
	// 50 offers at most
	var many []Ask
	for i := range int64(60) {
		many = append(many, ask(i, 1, 10_000, 10*One))
	}
	if e = EstimateBuy(NewBook([][]Ask{many}, false), band, p, me, 100*One, 0, 0); e.Fills != 50 || e.CS != 500*One || e.Incomplete {
		t.Errorf("fills: %+v", e)
	}
	// offers not seen matter only when the ones seen do not settle the buy
	part := NewBook([][]Ask{many[:3]}, false)
	if e = EstimateBuy(part, band, p, me, 100*One, 0, 0); !e.Incomplete {
		t.Errorf("incomplete: %+v", e)
	}
	if e = EstimateBuy(part, band, p, me, 300_000, 0, 0); e.Incomplete || e.CS != 25*One || e.Back != 0 {
		t.Errorf("incomplete: %+v", e)
	}
	if e = EstimateBuy(book, band, p, me, 100*One, 0, 0); e.Spent > 100*One-e.Fee {
		t.Error("spends more than the budget")
	}
}

func TestChecks(t *testing.T) {
	open := Status{State: TokenState{Normal: true}, PauseKnown: true, Band: Band{Day: 1, Ref: 10_000, Floor: 9_500, Ceil: 12_000}}
	with := func(f func(*Status)) Status { s := open; f(&s); return s }
	blocked := with(func(s *Status) { s.State.Blocked = true })
	single := with(func(s *Status) { s.Pause = SinglePause })
	full := with(func(s *Status) { s.Pause = FullPause })
	unknown := with(func(s *Status) { s.PauseKnown = false })
	before := with(func(s *Status) { s.Band = Band{Day: -1} })

	check := func(name string, err error, want string) {
		t.Helper()
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%s: %v, want %q", name, err, want)
		}
	}
	for _, c := range []struct {
		name      string
		s         Status
		cs, price Units
		mine      int
		want      string
	}{
		{"floor", open, 10 * One, 9_500, 19, ""}, {"ceiling", open, 10 * One, 12_000, 0, ""},
		{"small", open, 10*One - 1, 10_000, 0, "at least 10 CS"}, {"large", open, MaxCS + 1, 10_000, 0, "at most"},
		{"below", open, 10 * One, 9_499, 0, "outside"}, {"above", open, 10 * One, 12_001, 0, "outside"},
		{"twenty", open, 10 * One, 10_000, 20, "20 open offers"}, {"blocked", blocked, 10 * One, 10_000, 0, "blocked"},
		{"not started", before, 10 * One, 10_000, 0, "not started"},
		{"paused", full, 10 * One, 10_000, 0, ""}, {"pause unknown", unknown, 10 * One, 10_000, 0, ""},
	} {
		check("sell "+c.name, c.s.CheckSell(c.cs, c.price, c.mine), c.want)
	}

	buy := BuyInput{Amount: 100 * One, MaxPrice: 12_000, Balance: 100 * One, Params: Params{SwapFeeRate: 1000}, DailyCap: 4000 * One,
		Open: OpenCredits{0, 256, 8}, Window: &Window{0, 200_000 * One}}
	bw := func(f func(*BuyInput)) BuyInput { b := buy; f(&b); return b }
	for _, c := range []struct {
		name string
		s    Status
		b    BuyInput
		want string
	}{
		{"ok", open, buy, ""}, {"any price", open, bw(func(b *BuyInput) { b.MaxPrice = 0 }), ""},
		{"blocked", blocked, buy, "blocked"}, {"single", single, buy, "paused"}, {"full", full, buy, "paused"},
		{"unknown", unknown, buy, "could not read"}, {"not started", before, buy, "not started"},
		{"small", open, bw(func(b *BuyInput) { b.Amount = One - 1 }), "at least 1"},
		{"cap", open, bw(func(b *BuyInput) { b.DailyCap = 99 * One }), "at most 99"},
		{"balance", open, bw(func(b *BuyInput) { b.Balance-- }), "not enough"},
		{"price", open, bw(func(b *BuyInput) { b.MaxPrice = 9_499 }), "fee would be lost"},
		{"eight", open, bw(func(b *BuyInput) { b.Mine = 8 }), "8 buys"},
		{"busy, one of mine", open, bw(func(b *BuyInput) { b.Mine, b.Open = 1, OpenCredits{768, 256, 8} }), "too many"},
		{"busy, none of mine", open, bw(func(b *BuyInput) { b.Open = OpenCredits{768, 256, 8} }), ""},
		{"no slot", open, bw(func(b *BuyInput) { b.Open = OpenCredits{1024, 0, 8} }), "too many"},
		{"window", open, bw(func(b *BuyInput) { b.Window = &Window{0, 50_099 * One} }), "24 hours"},
		{"window just enough", open, bw(func(b *BuyInput) { b.Window = &Window{0, 50_000*One + 99_900_000} }), ""},
		{"window empty", open, bw(func(b *BuyInput) { b.Window = &Window{0, 0} }), "room for 0 csUSDC"},
		{"window unknown", open, bw(func(b *BuyInput) { b.Window = nil }), ""},
	} {
		check("buy "+c.name, c.s.CheckBuy(c.b), c.want)
	}

	p := Params{BridgeFee: 50_000, MinWithdrawal: 5 * One, DelayThreshold: 1000 * One, BridgeFeeRate: 5000}
	for _, c := range []struct {
		name                 string
		s                    Status
		amount, balance, cap Units
		want                 string
	}{
		{"ok", open, 5 * One, 5 * One, 4000 * One, ""}, {"small", open, 5*One - 1, 5 * One, 4000 * One, "at least 5"},
		{"balance", open, 6 * One, 5 * One, 4000 * One, "not enough"},
		{"cap is on the net", open, 4020 * One, 9000 * One, 4000 * One, ""}, {"above the cap", open, 4021 * One, 9000 * One, 4000 * One, "split it"},
		{"no fee while blocked", blocked, 4001 * One, 9000 * One, 4000 * One, "split it"}, {"blocked", blocked, 4000 * One, 9000 * One, 4000 * One, ""},
		{"single, small", single, 1000 * One, 9000 * One, 4000 * One, ""}, {"single, large", single, 1006 * One, 9000 * One, 4000 * One, "below 1000"},
		{"full", full, 5 * One, 5 * One, 4000 * One, "paused"}, {"unknown", unknown, 5 * One, 5 * One, 4000 * One, "could not read"},
	} {
		check("withdraw "+c.name, c.s.CheckWithdraw(c.amount, c.balance, c.cap, p), c.want)
	}
	check("collect", CheckCollect(1000), "")
	check("collect nothing", CheckCollect(999), "nothing to collect")
}

func TestClaimRoom(t *testing.T) {
	now := time.UnixMilli(1_800_000_000_000)
	fresh := Claim{CS: One, Untouched: now.Add(-claimEvict + time.Second)}
	old, tiny := Claim{CS: One, Untouched: now.Add(-claimEvict)}, Claim{CS: MinCollect - 1, Untouched: now}
	for _, c := range []struct {
		name      string
		claimable Units
		used      int64
		claims    []Claim
		want      bool
	}{
		{"free", 0, 767, nil, true}, {"full", 0, 768, []Claim{fresh}, false}, {"full, has a claim", 1, 1024, []Claim{fresh}, true},
		{"old one gives way", 0, 768, []Claim{fresh, old}, true}, {"tiny one gives way", 0, 1024, []Claim{fresh, tiny}, true},
	} {
		if got := ClaimRoom(c.claimable, Claims{c.used, 1024}, c.claims, now); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestArguments(t *testing.T) {
	for in, want := range map[string]string{"0.0105": "ask|0.0105", "1": "ask|1", "1000000": "ask|1000000", "0.010500": "ask|0.0105"} {
		if got := AskText(u(t, in)); got != want {
			t.Errorf("%s, want %s", got, want)
		}
	}
	// the examples of EIP-55
	for _, a := range []string{"0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed", "0xfB6916095ca1df60bB79Ce92cE3Ea74c37c5d359",
		"0xdbF03B407c01E7cD3CBea99509d93f8DDDC8C6FB", "0xD1220A0cf47c7B9Be7A2E6BA89F429762e7b9aDb"} {
		low := strings.ToLower(a)
		for _, in := range []string{a, low, " " + a + " ", "0x" + strings.ToUpper(a[2:])} {
			if got, err := EVMAddress(in); got != low || err != nil {
				t.Errorf("%s: %s %v", in, got, err)
			}
		}
		if ShowEVM(low) != a {
			t.Error(ShowEVM(low))
		}
		if _, err := EVMAddress(a, low); err == nil {
			t.Error("a refused address was accepted")
		}
	}
	for _, bad := range []string{"", "0x", "0x5AAeb6053F3E94C9b9A09f33669435E7Ef1BeAed", "5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed",
		"0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAe", "0x" + strings.Repeat("0", 40), "0x" + strings.Repeat("g", 40), keys.Address(wallet(1))} {
		if got, err := EVMAddress(bad); err == nil {
			t.Errorf("%q accepted as %s", bad, got)
		}
	}
}
