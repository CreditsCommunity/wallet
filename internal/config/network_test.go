package config

import (
	"path/filepath"
	"testing"
)

func TestNetworkDir(t *testing.T) {
	for n, want := range map[Network]string{Mainnet: "/d", "": "/d", Testnet: filepath.Join("/d", "testnet"), Private: filepath.Join("/d", "testnet")} {
		if got := NetworkDir("/d", n); got != want {
			t.Errorf("%q: %s, want %s", n, got, want)
		}
	}
}

// The built-in test network needs no configuration, always asks the node which network it is on,
// and never takes a profile's place.
func TestBuiltinProfiles(t *testing.T) {
	names := func(c *Config) (out []string) {
		for _, p := range c.Choices() {
			out = append(out, p.Name+"="+string(p.Network))
		}
		return
	}
	equal := func(got []string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%v, want %v", got, want)
		}
		for i := range got {
			if got[i] != want[i] {
				t.Fatalf("%v, want %v", got, want)
			}
		}
	}
	c := Default()
	equal(names(c), "local=mainnet", "testnet=testnet")
	if p, err := c.Resolve("", ""); err != nil || p.Name != "local" || !p.Network.IsMainnet() {
		t.Errorf("the start is not on mainnet: %+v %v", p, err)
	}
	p, err := c.Resolve("testnet", "")
	if err != nil || p.Network != Testnet || !p.RequireNetworkUUID || p.NodeKey != NodeKeyOff {
		t.Errorf("testnet: %+v %v", p, err)
	}
	// another node given by hand is mainnet, whatever the profile
	if p, err := c.Resolve("testnet", "10.0.0.1:9090"); err != nil || !p.Network.IsMainnet() {
		t.Errorf("--node: %+v %v", p, err)
	}
	c, err = Parse("[nodes.testnet]\naddress = \"10.0.0.7:9090\"\nnetwork = \"private\"\n", "x")
	if err != nil {
		t.Fatal(err)
	}
	equal(names(c), "testnet=private", "mainnet=mainnet")
	if p, _ := c.Resolve("testnet", ""); p.Address != "10.0.0.7:9090" {
		t.Errorf("the configuration's testnet: %+v", p)
	}
}
