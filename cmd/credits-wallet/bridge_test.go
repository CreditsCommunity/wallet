//go:build bridge_testnet

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/wallet/internal/bridge"
)

// The bridge's commands against testdata/fake_bridge.py. The addresses of a private network are read
// from a file only in builds with the tag bridge_testnet:
//
//	go test -tags bridge_testnet -run Bridge ./cmd/credits-wallet
const (
	bridgeToken    = "8qbHbw2BbbTHBW1sbeqakYXVKRQM8Ne7pLK7m6CVfeR3"
	bridgeExchange = "CktRuQ2mttgRGkXJtyksdKHjUdc2C4TgDzyB98oEzy8a"
	bridgeUUID     = "4242"
	polygonAddr    = "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed"
)

type bridgeRig struct {
	t              *testing.T
	fake           *fakeNode
	home, scenario string
	flags          []string
}

func newBridgeRig(t *testing.T) *bridgeRig {
	r := &bridgeRig{t: t, home: t.TempDir()}
	t.Setenv("CREDITS_WALLET_HOME", r.home)
	r.scenario = filepath.Join(r.home, "scenario.json")
	r.set(nil)
	diag := fmt.Sprint(freePort(t))
	r.fake = startFakeNode(t, "--bridge", r.scenario, "--diag-port", diag, "--network-uuid", bridgeUUID)
	write := func(name, text string) string {
		path := filepath.Join(r.home, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	t.Setenv(bridge.TestFileVar, write("bridge.json", `{"`+bridgeUUID+`": {"token": "`+bridgeToken+`", "exchange": "`+bridgeExchange+`",
		"vault": "0xfb6916095ca1df60bb79ce92ce3ea74c37c5d359", "usdc": "0xdbf03b407c01e7cd3cbea99509d93f8dddc8c6fb", "claim_page": "https://claim.example"}}`))
	write("config.toml", "node = \"private\"\n[nodes.private]\naddress = \""+r.fake.addr+"\"\ndiag = \"127.0.0.1:"+diag+"\"\nnetwork = \"private\"\n")
	pw := write("pw", "a test password\n")
	if out, code := runWallet(t, "account", "import", "test", write("key.txt", testKey+"\n"), "--password-file", pw); code != 0 {
		t.Fatal("import", out)
	}
	r.flags = []string{"--password-file", pw, "--yes", "--json", "--wait", "3"}
	return r
}

// set changes the scenario of the fake bridge.
func (r *bridgeRig) set(s map[string]any) {
	r.t.Helper()
	all := map[string]any{"token": bridgeToken, "exchange": bridgeExchange}
	for k, v := range s {
		all[k] = v
	}
	data, _ := json.Marshal(all)
	// whole: the fake reads it at any moment
	if err := os.WriteFile(r.scenario+".new", data, 0o600); err != nil {
		r.t.Fatal(err)
	}
	if err := os.Rename(r.scenario+".new", r.scenario); err != nil {
		r.t.Fatal(err)
	}
}

type opJSON struct {
	Operation struct {
		Kind, Outcome string
		ID            *int64
	}
	Error string
	Fee   string `json:"fee_cs"`
	Page  string `json:"claim_page"`
}

// do runs a bridge command that sends, and wants its exit code and outcome.
func (r *bridgeRig) do(code int, outcome string, args ...string) (opJSON, string) {
	r.t.Helper()
	out, stderr, got := runWallet2(r.t, append(append([]string{"bridge"}, args...), r.flags...)...)
	var v opJSON
	if err := json.Unmarshal([]byte(out), &v); err != nil || got != code || v.Operation.Outcome != outcome {
		r.t.Fatalf("bridge %v: exit %d, %v, want %d %q\n%s%s\n%s", args, got, err, code, outcome, out, stderr, r.fake.Log())
	}
	return v, stderr
}

// refused wants a command that fails before anything is sent.
func (r *bridgeRig) refused(why string, args ...string) {
	r.t.Helper()
	before := strings.Count(r.fake.Log(), "BRIDGE ")
	v, _ := r.do(1, "", args...)
	if !strings.Contains(v.Error, why) {
		r.t.Errorf("bridge %v: %q, want %q", args, v.Error, why)
	}
	time.Sleep(100 * time.Millisecond) // the log comes through a pipe
	if n := strings.Count(r.fake.Log(), "BRIDGE "); n != before {
		r.t.Errorf("bridge %v was sent", args)
	}
}

type statusJSON struct {
	State   string
	CsUSDC  string `json:"csusdc"`
	Collect string `json:"cs_to_collect"`
	Offers  []struct {
		ID        int64
		CS, Price string
		Mine      bool
	}
	Buys       []struct{ ID int64 } `json:"buys_in_progress"`
	Operations []struct{ Kind, Outcome string }
}

func (r *bridgeRig) status() statusJSON {
	r.t.Helper()
	out, stderr, code := runWallet2(r.t, "bridge", "status", "test", "--json")
	var s statusJSON
	if err := json.Unmarshal([]byte(out), &s); err != nil || code != 0 {
		r.t.Fatalf("status: %d %v\n%s%s", code, err, out, stderr)
	}
	return s
}

func TestBridgeTrade(t *testing.T) {
	r := newBridgeRig(t)
	if s := r.status(); s.State != "open" || s.CsUSDC != "500" || len(s.Offers) != 2 || s.Collect != "0" {
		t.Fatalf("%+v", s)
	}

	// csUSDC received through the bridge: the node's token cache does not know the holder
	tokens := func() string {
		out, stderr, code := runWallet2(t, "tokens", "test", "--json")
		if code != 0 {
			t.Fatalf("tokens: %d %s%s", code, out, stderr)
		}
		return strings.Join(strings.Fields(out), " ")
	}
	if out := tokens(); !strings.Contains(out, `"token": "`+bridgeToken+`", "code": "csUSDC"`) || !strings.Contains(out, `"balance": "500", "bridge": true`) || !strings.Contains(out, `"complete": true`) {
		t.Errorf("csUSDC is not listed: %s", out)
	}

	// an offer, and its cancel
	v, _ := r.do(0, "done", "sell", "test", "50", "0.0115")
	if v.Operation.ID == nil || *v.Operation.ID != 2 || v.Fee != "0.01748" {
		t.Errorf("sell: %+v", v)
	}
	if !r.fake.waitLog("BRIDGE payable(ask|0.0115) inner id 7, max fee ") {
		t.Error(r.fake.Log())
	}
	if s := r.status(); len(s.Offers) != 3 || !s.Offers[2].Mine || s.Offers[2].CS != "50" {
		t.Errorf("%+v", s)
	}
	r.refused("belongs to another wallet", "cancel", "test", "0")
	r.refused("no open offer 9", "cancel", "test", "9")
	r.do(0, "done", "cancel", "test", "2")

	// 10 csUSDC: 400 CS at 0.010, the rest at 0.011
	r.do(0, "done", "buy", "test", "10")
	if !r.fake.waitLog("BRIDGE toExchange(v_big_decimal='10', v_big_decimal='0.012')") {
		t.Error(r.fake.Log())
	}
	s := r.status()
	if s.Collect != "940.90909" || len(s.Buys) != 0 {
		t.Errorf("%+v", s)
	}
	r.do(0, "done", "collect", "test")
	r.refused("nothing to collect", "collect", "test")

	// to Polygon, in lower case, 0.05 of fee
	v, _ = r.do(0, "done", "withdraw", "test", "6", polygonAddr)
	if v.Page != "https://claim.example" || !r.fake.waitLog("BRIDGE burnForEvm(v_big_decimal='6', v_string='"+strings.ToLower(polygonAddr)+"')") {
		t.Errorf("%+v\n%s", v, r.fake.Log())
	}
	if s := r.status(); len(s.Operations) != 0 {
		t.Errorf("operations without outcome: %+v", s.Operations)
	}
}

func TestBridgeRefusals(t *testing.T) {
	r := newBridgeRig(t)
	r.refused("at least 10 CS", "sell", "test", "9", "0.01")
	r.refused("outside the accepted range", "sell", "test", "20", "0.013")
	r.refused("not enough CS", "sell", "test", "100", "0.01") // the max fee does not fit
	r.refused("not enough csUSDC", "buy", "test", "501")
	r.refused("below the accepted range", "buy", "test", "10", "--max-price", "0.009")
	r.refused("capital letters", "withdraw", "test", "6", strings.Replace(polygonAddr, "aA", "Aa", 1))
	r.refused("address of the bridge", "withdraw", "test", "6", "0xfb6916095ca1df60bb79ce92ce3ea74c37c5d359")

	r.set(map[string]any{"pause": 1})
	r.refused("paused", "buy", "test", "10")
	r.do(0, "done", "withdraw", "test", "6", polygonAddr) // small: accepted
	r.set(map[string]any{"pause": 2})
	r.refused("paused", "withdraw", "test", "6", polygonAddr)
	r.set(map[string]any{"pause": "unreadable"})
	r.refused("could not read whether the bridge is paused", "buy", "test", "10")
	if s := r.status(); s.State != "unknown" {
		t.Errorf("%+v", s)
	}
	r.set(map[string]any{"blocked": true})
	r.refused("blocked", "sell", "test", "20", "0.01")
	r.refused("blocked", "buy", "test", "10")

	// the reviews warn
	r.set(map[string]any{"claims": 768})
	plan := func(want string, args ...string) {
		t.Helper()
		_, stderr, code := runWallet2(t, append([]string{"bridge"}, args...)...) // no --yes, no terminal
		if code != 1 || !strings.Contains(stderr, want) || !strings.Contains(stderr, "no terminal to confirm") {
			t.Errorf("bridge %v: %d, want %q\n%s", args, code, want, stderr)
		}
	}
	plan("may get NO place", "buy", "test", "10")
	r.set(nil)
	plan("NOTHING would be bought", "buy", "test", "10", "--max-price", "0.0095")
	plan("0.099609375 CS signed", "sell", "test", "20", "0.01")
	// and say what the screen says
	plan("you may wait long, or never find a buyer", "sell", "test", "20", "0.01")
	plan("Others can trade first", "buy", "test", "10")
	plan("this cannot be undone", "withdraw", "test", "6", polygonAddr)
	plan("24 hours or longer", "withdraw", "test", "6", polygonAddr)

	for _, args := range [][]string{{"bridge"}, {"bridge", "status"}, {"bridge", "sell", "test", "20"}, {"bridge", "burn", "test"}, {"bridge", "collect", "test", "--max-price", "1"}} {
		if _, code := runWallet(t, args...); code != 2 {
			t.Errorf("%v: exit %d", args, code)
		}
	}
	// a network without the bridge
	t.Setenv(bridge.TestFileVar, "")
	r.refused("not available on this network", "sell", "test", "20", "0.01")
}

func TestBridgeOutcomes(t *testing.T) {
	r := newBridgeRig(t)
	// answers lost: the operations are found in the contracts' state
	r.set(map[string]any{"lost_answer": true})
	if v, _ := r.do(0, "done", "sell", "test", "20", "0.0115"); v.Operation.ID == nil || *v.Operation.ID != 2 {
		t.Errorf("%+v", v)
	}
	r.do(0, "done", "buy", "test", "5", "--max-price", "any")

	// recorded and refused by the contract: unknown first, and no other buy meanwhile
	r.set(map[string]any{"refuse": true})
	_, stderr := r.do(1, "unknown", "buy", "test", "7")
	if !strings.Contains(stderr, "do not repeat it") {
		t.Error(stderr)
	}
	r.set(nil)
	r.refused("no known outcome yet", "buy", "test", "7")
	if s := r.status(); len(s.Operations) != 1 || s.Operations[0].Outcome != "unknown" {
		t.Errorf("%+v", s.Operations)
	}
	// another kind goes on
	r.do(0, "done", "cancel", "test", "2")

	// six minutes later (its block moved back in the journal): refused, and buying is open again
	files, _ := filepath.Glob(filepath.Join(r.home, "testnet", "bridge", testAddr, "*.json"))
	moved := 0
	for _, f := range files {
		data, _ := os.ReadFile(f)
		var op map[string]any
		if err := json.Unmarshal(data, &op); err != nil {
			t.Fatal(err)
		}
		if op["outcome"] != "unknown" {
			continue
		}
		at, err := time.Parse(time.RFC3339, op["in_block"].(string))
		if err != nil {
			t.Fatal(err)
		}
		op["in_block"] = at.Add(-6 * time.Minute)
		data, _ = json.Marshal(op)
		os.WriteFile(f, data, 0o600)
		moved++
	}
	if len(files) != 4 || moved != 1 {
		t.Fatalf("%d entries, %d unknown", len(files), moved)
	}
	if s := r.status(); len(s.Operations) != 1 || s.Operations[0].Outcome != "refused" {
		t.Errorf("%+v", s.Operations)
	}

	// no relayer: the buy is registered and shown in progress
	r.set(map[string]any{"hold": true})
	r.do(0, "done", "buy", "test", "7")
	if s := r.status(); len(s.Buys) != 1 || s.Buys[0].ID != 1 {
		t.Errorf("%+v", s)
	}

	// no journal, no send
	dir := filepath.Join(r.home, "testnet", "bridge", testAddr)
	os.Rename(dir, dir+".kept")
	os.WriteFile(dir, []byte("not a folder"), 0o600)
	r.refused("", "withdraw", "test", "6", polygonAddr)
}
