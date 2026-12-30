package tui

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CreditsCommunity/wallet/internal/config"
	"github.com/CreditsCommunity/wallet/internal/keys"
	"github.com/CreditsCommunity/wallet/internal/wallet"
)

const (
	flowToken    = "8qbHbw2BbbTHBW1sbeqakYXVKRQM8Ne7pLK7m6CVfeR3"
	flowExchange = "CktRuQ2mttgRGkXJtyksdKHjUdc2C4TgDzyB98oEzy8a"
)

// flow drives the interface with keys only, against testdata/fake_bridge.py.
type flow struct {
	t        *testing.T
	m        *model
	scenario string
}

func (f *flow) set(s map[string]any) {
	f.t.Helper()
	all := map[string]any{"token": flowToken, "exchange": flowExchange}
	for k, v := range s {
		all[k] = v
	}
	data, _ := json.Marshal(all)
	if err := os.WriteFile(f.scenario+".new", data, 0o600); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Rename(f.scenario+".new", f.scenario); err != nil {
		f.t.Fatal(err)
	}
}

// run does a command and what follows from it; the timers are not waited for.
func (f *flow) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case nil:
	case tea.BatchMsg:
		for _, c := range msg {
			f.run(c)
		}
	default:
		if strings.HasPrefix(fmt.Sprintf("%T", msg), "tui.") {
			_, next := f.m.Update(msg)
			f.run(next)
		}
	}
}

func (f *flow) key(k string) {
	_, cmd := f.m.Update(pressKey(k))
	if len(k) == 1 { // a letter in a field asks only for the cursor to blink
		if _, form := f.m.screen.(*sendScreen); form && f.m.screen.(*sendScreen).step != sendPreparing {
			return
		}
	}
	f.run(cmd)
}

func (f *flow) text(s string) {
	f.m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)})
}

func (f *flow) sees(want ...string) {
	f.t.Helper()
	v := flat(f.m.View())
	for _, w := range want {
		if !strings.Contains(v, w) {
			f.t.Fatalf("missing %q:\n%s", w, f.m.View())
		}
	}
}

// sign reads the review to its end and signs it.
func (f *flow) sign() {
	f.t.Helper()
	s := f.m.screen.(*sendScreen)
	if s.step != sendReview {
		f.t.Fatalf("no review:\n%s", f.m.View())
	}
	for range 5 {
		f.m.View()
		f.m.Update(pressKey("pgdown"))
	}
	f.m.View()
	f.key("enter")
	if s.step != sendDone {
		f.t.Fatalf("not sent:\n%s", f.m.View())
	}
}

func freeAddr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

func newFlow(t *testing.T) *flow {
	if err := exec.Command("python3", "-c", "import thriftpy2, nacl, base58").Run(); err != nil {
		if os.Getenv("CREDITS_WALLET_FAKE_NODE") == "1" {
			t.Fatalf("python3 with thriftpy2, PyNaCl and base58 is needed: %v", err)
		}
		t.Skip("python3 with thriftpy2, PyNaCl and base58 not available")
	}
	home, env := t.TempDir(), os.Environ()        // python finds its packages in the real home
	if err := os.Chmod(home, 0o700); err != nil { // the folder of the bridge's addresses
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	f := &flow{t: t, scenario: filepath.Join(home, "scenario.json")}
	f.set(nil)
	addresses := filepath.Join(home, "bridge.json")
	if err := os.WriteFile(addresses, []byte(`{"4242": {"token": "`+flowToken+`", "exchange": "`+flowExchange+`",
		"vault": "0xfb6916095ca1df60bb79ce92ce3ea74c37c5d359", "usdc": "0xdbf03b407c01e7cd3cbea99509d93f8dddc8c6fb", "claim_page": "https://claim.example"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	api, diag := freeAddr(t), freeAddr(t)
	_, port, _ := net.SplitHostPort(api)
	_, diagPort, _ := net.SplitHostPort(diag)
	node := exec.Command("python3", "../../testdata/fake_node.py", "--port", port, "--bridge", f.scenario, "--diag-port", diagPort, "--network-uuid", "4242")
	node.Env = env
	if err := node.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { node.Process.Kill(); node.Wait() })
	for _, a := range []string{api, diag} {
		for end := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			c, err := net.DialTimeout("tcp", a, time.Second)
			if err == nil {
				c.Close()
				break
			}
			if time.Now().After(end) {
				t.Fatal("the fake node does not answer: ", err)
			}
		}
	}

	w := wallet.New(config.Default(), config.Profile{Name: "private", Address: api, Diag: diag, Network: config.Private, BridgeFile: addresses}, filepath.Join(home, ".credits-wallet"))
	w.KDF = lightKDF()
	seed, _ := keys.NewMasterSeed()
	if _, err := w.CreateAccount("main", keys.DeriveKey(&seed), []byte("pw")); err != nil {
		t.Fatal(err)
	}
	f.m = newModel(w)
	f.m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	f.run(f.m.loadAccounts())
	f.key("enter")
	f.text("pw")
	f.key("enter")
	if f.m.unlocked == nil {
		t.Fatalf("not unlocked:\n%s", f.m.View())
	}
	return f
}

// Others buy the offers between the review and the signature: the buy would pay its fee for nothing.
func TestBridgeOffersGone(t *testing.T) {
	f := newFlow(t)
	f.key("x")
	f.key("b")
	f.text("10")
	f.key("enter")
	f.key("enter")
	f.sees("10 csUSDC, at most 0.012")
	f.set(map[string]any{"offers_gone": true})
	f.sign()
	f.sees("nothing was sent", "the offers have changed")
	f.key("enter")
	if n := len(f.m.screen.(*bridgeScreen).now.Ops); n != 0 {
		t.Errorf("%d operations in the journal, want none", n)
	}
}

func TestBridgeFlow(t *testing.T) {
	f := newFlow(t)

	// the csUSDC the node's token cache does not know: on the main screen and among the tokens
	f.run(f.m.refreshCurrent())
	f.sees("Tokens csUSDC 500", "1 token")
	f.key("t")
	f.sees("csUSDC 500", flowToken, "Decimals 6", "the USDC bridge's token")
	f.key("esc")
	f.key("x")
	f.sees("Bridge open", "500 csUSDC", "0.0095 to 0.012", "400 0.010000", "My offers none")

	// a refusal keeps what was typed; then the offer is made
	f.key("s")
	f.text("9")
	f.key("enter")
	f.text("0.0115")
	f.key("enter")
	f.sees("at least 10 CS", "0.0115")
	s := f.m.screen.(*sendScreen)
	s.fields.inputs[0].SetValue("50")
	f.key("enter")
	f.sees("50 CS at 0.0115", "0.575 csUSDC if all is bought", "0.099609375 CS signed")
	f.sign()
	f.sees("✓ offer 2 is open: 50 CS at 0.0115 csUSDC")
	f.key("enter")
	f.sees("> 2 50 0.011500", "offer 2 is open")

	// its cancel
	f.key("x")
	f.sees("2: about 50 CS come back")
	f.sign()
	f.sees("✓ offer 2 is closed")
	f.key("enter")
	f.sees("My offers none")

	// a buy with no relayer, then one carried out, and its collection
	f.set(map[string]any{"hold": true})
	f.key("b")
	f.text("7")
	f.key("enter")
	f.key("enter")
	f.sees("7 csUSDC, at most 0.012")
	f.sign()
	f.sees("✓ buy 0 is registered")
	f.key("enter")
	f.sees("buy 0 6.95 csUSDC waiting for the relayers")
	f.set(nil)
	f.key("b")
	f.text("10")
	f.key("enter")
	f.key("enter")
	f.sign()
	f.key("enter")
	f.sees("[c] collect CS")
	f.key("c")
	f.sees("to this account")
	f.sign()
	f.sees("✓ collected")
	f.key("enter")

	// to Polygon
	f.key("w")
	f.text("6")
	f.key("enter")
	f.text("0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed")
	f.key("enter")
	f.sees("cannot be undone")
	f.sign()
	f.sees("✓ withdrawal 0 is registered", "https://claim.example")
	f.key("enter")
	f.key("h")
	f.sees("offer 2 is closed", "withdrawal 0 is registered", "Withdrawals are collected at https://claim.example")
	f.key("esc")

	// paused between the review and the signature: nothing is sent
	f.key("w")
	f.text("6")
	f.key("enter")
	f.text("0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed")
	f.key("enter")
	f.set(map[string]any{"pause": 2})
	f.sign()
	f.sees("nothing was sent", "paused")
	f.key("enter")
	f.sees("PAUSED: no buys or withdrawals")
	if v := f.m.View(); strings.Contains(v, "[w]") {
		t.Errorf("a withdrawal is offered under a full pause:\n%s", v)
	}
	if n := len(f.m.screen.(*bridgeScreen).now.Ops); n != 6 {
		t.Errorf("%d operations in the journal, want 6", n)
	}

	// a network without the bridge
	if err := os.Remove(f.m.w.Profile.BridgeFile); err != nil {
		t.Fatal(err)
	}
	f.key("esc")
	f.key("x")
	f.sees("not available on this network")
}
