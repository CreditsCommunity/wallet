package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/wallet/internal/amount"
	"github.com/CreditsCommunity/wallet/internal/bridge"
)

// The commands against the bridge's real contracts and relayers, on the private network that the
// bridge's repository starts (live.sh). Two new accounts trade: an offer bought in part and
// cancelled, a buy whose CS the relayers send, one with a rest and collected by hand, a withdrawal; what
// each step really costs is logged.
//
//	CREDITS_WALLET_BRIDGE_LIVE=.../live.json CREDITS_WALLET_BRIDGE_LIVE_SH=.../live.sh \
//	CREDITS_WALLET_BRIDGE_TESTNET_FILE=.../wallet-testnet.json \
//	go test -count=1 -timeout 60m -v -run '^TestBridgeLive$' ./cmd/credits-wallet
const (
	liveVar     = "CREDITS_WALLET_BRIDGE_LIVE"
	liveShVar   = "CREDITS_WALLET_BRIDGE_LIVE_SH"
	liveFileVar = "CREDITS_WALLET_BRIDGE_TESTNET_FILE"
)

func TestBridgeLive(t *testing.T) {
	file, script := os.Getenv(liveVar), os.Getenv(liveShVar)
	if file == "" && script == "" {
		t.Skip("no private network with the bridge: " + liveVar + " and " + liveShVar + " are not set")
	}
	if script == "" || os.Getenv(liveFileVar) == "" {
		t.Fatalf("%s, %s and %s go together", liveVar, liveShVar, liveFileVar)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var net struct{ Nodes []struct{ API, Diag string } }
	if err := json.Unmarshal(data, &net); err != nil || len(net.Nodes) == 0 {
		t.Fatalf("%s: %v, %d nodes", file, err, len(net.Nodes))
	}
	sh := func(args ...string) {
		t.Helper()
		start := time.Now()
		out, err := exec.Command(script, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("live.sh %v: %v\n%s", args, err, out)
		}
		t.Logf("live.sh %v (%s): %s", args, time.Since(start).Round(time.Second), strings.TrimSpace(string(out)))
	}
	r := &liveRig{t: t, file: os.Getenv(liveFileVar), patience: 10 * time.Minute, quiet: 15,
		fund:  func(address string) { sh("fund", address) },
		claim: func(id int64) { sh("claim", fmt.Sprint(id)) }}
	// A deposit also buys CS with 2 % of it, at least 1 csUSDC, some time after the rest is credited:
	// with no offers that part comes back. It must be over before the first offer, or it buys from it.
	r.deposit = func(address, usdc string) {
		sh("deposit", address, usdc)
		all := r.units(usdc)
		r.until("the part of the deposit for CS back", func() string {
			if s := r.status("buyer"); r.units(s.CsUSDC) < all-all/100 { // the fees are about 0.5 %
				return s.CsUSDC + " csUSDC, " + s.Collect + " CS to collect"
			}
			return ""
		})
	}
	r.open(net.Nodes[0].API, net.Nodes[0].Diag)
	r.trade()
}

// The same steps against the fake bridge, so that the test itself is known to work.
func TestBridgeLiveStepsOnFake(t *testing.T) {
	home := t.TempDir()
	if err := os.Chmod(home, 0o700); err != nil { // the folder of the bridge's addresses
		t.Fatal(err)
	}
	scenario, addresses := filepath.Join(home, "scenario.json"), filepath.Join(home, "bridge.json")
	for path, text := range map[string]string{
		scenario: `{"token": "` + bridgeToken + `", "exchange": "` + bridgeExchange + `", "ledger": true}`,
		addresses: `{"` + bridgeUUID + `": {"token": "` + bridgeToken + `", "exchange": "` + bridgeExchange + `",
			"vault": "0xfb6916095ca1df60bb79ce92ce3ea74c37c5d359", "usdc": "0xdbf03b407c01e7cd3cbea99509d93f8dddc8c6fb", "claim_page": "https://claim.example"}}`,
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	diag := fmt.Sprint(freePort(t))
	fake := startFakeNode(t, "--bridge", scenario, "--diag-port", diag, "--network-uuid", bridgeUUID)
	claimed := int64(-1)
	deliver := func(on bool) {
		text := `{"token": "` + bridgeToken + `", "exchange": "` + bridgeExchange + `", "ledger": true, "deliver": ` + fmt.Sprint(on) + `}`
		if err := os.WriteFile(scenario, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := &liveRig{t: t, file: addresses, patience: 10 * time.Second, quiet: 1,
		fund: func(string) {}, deposit: func(string, string) {}, claim: func(id int64) { claimed = id }, deliver: deliver}
	r.open(fake.addr, "127.0.0.1:"+diag)
	r.trade()
	if claimed != 0 {
		t.Errorf("claimed %d", claimed)
	}
}

type liveRig struct {
	t        *testing.T
	file     string        // the bridge's addresses
	patience time.Duration // for what the relayers do
	quiet    int           // seconds without a change after which a balance counts as final
	flags    []string

	fund    func(address string)
	deposit func(address, usdc string)
	claim   func(id int64)
	deliver func(on bool) // the fake's relayers send the bought CS, or not; nil: real ones, after a minute
}

// open makes the wallet's folder with a node of the network.
func (r *liveRig) open(api, diag string) {
	home := r.t.TempDir()
	r.t.Setenv("CREDITS_WALLET_HOME", home)
	pw := filepath.Join(home, "pw")
	for path, text := range map[string]string{pw: "a test password\n", filepath.Join(home, "config.toml"): "node = \"private\"\n[nodes.private]\naddress = \"" + api + "\"\ndiag = \"" + diag + "\"\nnetwork = \"private\"\nbridge_file = \"" + r.file + "\"\n"} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			r.t.Fatal(err)
		}
	}
	r.flags = []string{"--password-file", pw, "--yes", "--json", "--wait", fmt.Sprint(int(r.patience.Seconds()))}
}

// account makes a new account and returns its address.
func (r *liveRig) account(name string) string {
	r.t.Helper()
	home := os.Getenv("CREDITS_WALLET_HOME")
	out, stderr, code := runWallet2(r.t, "account", "new", name, "--words-file", filepath.Join(home, name+".words"), "--password-file", filepath.Join(home, "pw"))
	if code != 0 {
		r.t.Fatalf("account new: %d %s%s", code, out, stderr)
	}
	out, stderr, code = runWallet2(r.t, "account", "address", name)
	if code != 0 {
		r.t.Fatalf("account address: %d %s%s", code, out, stderr)
	}
	return strings.TrimSpace(out)
}

// status reads the bridge; a read that fails is tried again, since the contracts change meanwhile.
func (r *liveRig) status(account string) (s liveStatus) {
	r.t.Helper()
	r.until("the bridge's status", func() string {
		out, stderr, code := runWallet2(r.t, "bridge", "status", account, "--json")
		s = liveStatus{}
		if err := json.Unmarshal([]byte(out), &s); err != nil || code != 0 {
			return fmt.Sprintf("exit %d, %v\n%s%s", code, err, out, stderr)
		}
		return ""
	})
	return s
}

type liveStatus struct {
	statusJSON
	Reference string `json:"price_reference"`
}

// until repeats a look until it returns no complaint.
func (r *liveRig) until(what string, look func() string) {
	r.t.Helper()
	start := time.Now()
	for {
		why := look()
		if why == "" {
			if d := time.Since(start); d > 5*time.Second {
				r.t.Logf("%s: after %s", what, d.Round(time.Second))
			}
			return
		}
		if time.Since(start) > r.patience {
			r.t.Fatalf("%s: not after %s: %s", what, r.patience, why)
		}
		time.Sleep(time.Second)
	}
}

func (r *liveRig) cs(account string) amount.Amount {
	r.t.Helper()
	out, stderr, code := runWallet2(r.t, "balance", account, "--json")
	var rows []struct {
		CS string `json:"balance_cs"`
	}
	if err := json.Unmarshal([]byte(out), &rows); err != nil || code != 0 || len(rows) != 1 {
		r.t.Fatalf("balance: %d %v %s%s", code, err, out, stderr)
	}
	a, err := amount.Parse(rows[0].CS)
	if err != nil {
		r.t.Fatal(err)
	}
	return a
}

// do sends an operation that must be done, and logs what it cost: the account's CS before, plus what
// it must gain, less its CS after, once they no longer change. The contract's own transfer and the
// new state's fee come some blocks after the call.
func (r *liveRig) do(gain amount.Amount, account string, args ...string) opJSON {
	r.t.Helper()
	before, start := r.cs(account), time.Now()
	out, stderr, code := runWallet2(r.t, append(append([]string{"bridge", args[0], account}, args[1:]...), r.flags...)...)
	var v opJSON
	if err := json.Unmarshal([]byte(out), &v); err != nil || code != 0 || v.Operation.Outcome != "done" {
		r.t.Fatalf("bridge %v: exit %d, %v\n%s%s", args, code, err, out, stderr)
	}
	took := time.Since(start).Round(time.Second)
	max, _ := amount.Parse("0.1") // the max fee signed
	var cost, last amount.Amount
	same := 0
	r.until(fmt.Sprintf("the CS after bridge %v", args), func() string {
		cost = before.Add(gain).Add(r.cs(account).Neg())
		if cost.Cmp(last) != 0 {
			last, same = cost, 0
		} else {
			same++
		}
		if cost.Sign() > 0 && cost.Cmp(max) <= 0 && same >= r.quiet {
			return ""
		}
		return "cost " + cost.String() + " CS"
	})
	call := "unknown" // the node's answer did not have it
	if v.Fee != "" {
		call = v.Fee + " CS"
	}
	r.t.Logf("COST bridge %s: %s CS in all, the call itself %s (done after %s)", args[0], cost, call, took)
	return v
}

func (r *liveRig) units(text string) bridge.Units {
	r.t.Helper()
	if text == "0" {
		return 0
	}
	u, err := bridge.ParseUnits(text)
	if err != nil {
		r.t.Fatalf("%q: %v", text, err)
	}
	return u
}

// bought waits until a buy is over: nothing is left to collect, the rest came back.
func (r *liveRig) bought(csusdc bridge.Units) {
	r.t.Helper()
	r.until("the buy over", func() string {
		s := r.status("buyer")
		if len(s.Buys) != 0 || s.Collect != "0" || r.units(s.CsUSDC) != csusdc {
			return fmt.Sprintf("%d buys open, %s CS to collect, %s csUSDC (want %s)", len(s.Buys), s.Collect, s.CsUSDC, csusdc)
		}
		return ""
	})
}

func (r *liveRig) trade() {
	t := r.t
	const one = bridge.One
	seller, buyer := r.account("seller"), r.account("buyer")
	r.fund(seller)
	r.fund(buyer)
	r.deposit(buyer, "20")

	s := r.status("buyer")
	if s.State != "open" || len(s.Offers) != 0 || r.units(s.CsUSDC) < 15*one || s.Collect != "0" {
		t.Fatalf("a fresh network, open, with 20 csUSDC deposited is needed: %+v", s)
	}
	usdc, price := r.units(s.CsUSDC), r.units(s.Reference)
	earned := r.units(r.status("seller").CsUSDC)
	// the whole CS an amount of csUSDC buys at the reference price
	whole := func(u bridge.Units) bridge.Units { return u * one / price / one * one }
	// what a quantity costs, rounded up to a millionth
	value := func(cs bridge.Units) bridge.Units { return (cs*price + one - 1) / one }

	// an offer worth 2 csUSDC, of which 1 csUSDC (0.95 after the fee) buys a part
	offered := whole(2 * one)
	v := r.do(offered.Amount().Neg(), "seller", "sell", offered.String(), price.String())
	if v.Operation.ID == nil {
		t.Fatalf("the offer has no number: %+v", v)
	}
	offer := fmt.Sprint(*v.Operation.ID)
	r.do(amount.Amount{}, "buyer", "buy", "1", "--max-price", "any")
	cs := (one - one/20) * one / price
	paid := value(cs)
	usdc += -one + (one - one/20) - paid
	// the relayers send the CS by themselves
	want := r.cs("buyer").Add(cs.Amount())
	if r.deliver != nil {
		r.deliver(true)
	}
	r.bought(usdc)
	r.until("the CS sent by the relayers", func() string {
		if got := r.cs("buyer"); got.Cmp(want) != 0 {
			return got.String() + " CS, want " + want.String()
		}
		return ""
	})
	if r.deliver != nil {
		r.deliver(false)
	}
	earned += paid
	r.until("the seller's csUSDC", func() string {
		if s = r.status("seller"); r.units(s.CsUSDC) != earned {
			return s.CsUSDC + ", want " + earned.String()
		}
		return ""
	})
	left := offered - cs
	if len(s.Offers) != 1 || !s.Offers[0].Mine || r.units(s.Offers[0].CS) != left {
		t.Fatalf("the offer bought in part: %+v, want %s CS left", s.Offers, left)
	}

	// what is left comes back
	r.do(left.Amount(), "seller", "cancel", offer)
	if s = r.status("seller"); len(s.Offers) != 0 {
		t.Fatalf("after the cancel: %+v", s.Offers)
	}

	// an offer worth 1 csUSDC, bought whole with 3: the rest comes back
	offered = whole(one)
	r.do(offered.Amount().Neg(), "seller", "sell", offered.String(), price.String())
	r.do(amount.Amount{}, "buyer", "buy", "3")
	usdc -= one/20 + value(offered)
	// collected by hand in the minute before the relayers would send them
	r.until("the CS to collect", func() string {
		if s = r.status("buyer"); r.units(s.Collect) != offered {
			return s.Collect + " CS to collect, want " + offered.String()
		}
		return ""
	})
	r.do(offered.Amount(), "buyer", "collect")
	r.bought(usdc)
	if s = r.status("buyer"); len(s.Offers) != 0 {
		t.Fatalf("after the second buy: %+v", s.Offers)
	}

	v = r.do(amount.Amount{}, "buyer", "withdraw", "6", polygonAddr)
	usdc -= 6 * one
	if s = r.status("buyer"); r.units(s.CsUSDC) != usdc || v.Page == "" || v.Operation.ID == nil {
		t.Fatalf("after the withdrawal: %+v, want %s csUSDC; %+v", s, usdc, v)
	}
	r.claim(*v.Operation.ID)

	for _, a := range []string{"seller", "buyer"} {
		if s := r.status(a); len(s.Operations) != 0 {
			t.Errorf("%s has operations without a known outcome: %+v", a, s.Operations)
		}
	}
}
