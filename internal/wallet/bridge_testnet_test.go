package wallet

import (
	"errors"
	"testing"

	"github.com/CreditsCommunity/wallet/internal/bridge"
	"github.com/CreditsCommunity/wallet/internal/config"
	"github.com/CreditsCommunity/wallet/internal/node"
)

func TestLocalNode(t *testing.T) {
	for a, want := range map[string]bool{
		"127.0.0.1:9090": true, "localhost:9090": true, "[::1]:9090": true, "10.1.2.3:9090": true, "192.168.1.9:9090": true,
		"172.17.0.2:9090": true, "[::ffff:10.0.0.1]:9090": true, "203.0.113.7:9090": false, "[2001:db8::1]:9090": false,
		"127.0.0.1.example.com:9090": false, "node.example:9090": false, "0.0.0.0:9090": false, "": false, "127.0.0.1": false,
	} {
		if got := localNode(a); got != want {
			t.Errorf("%q: %v", a, got)
		}
	}
}

// No file is read on mainnet, nor with a node that is not on this machine or a private network.
func TestBridgeFileOnlyOnTestNetworks(t *testing.T) {
	for _, p := range []config.Profile{
		{Address: "127.0.0.1:9090", Network: config.Mainnet, BridgeFile: "/nonexistent"},
		{Address: "203.0.113.7:9090", Network: config.Testnet, BridgeFile: "/nonexistent"},
	} {
		w := &Wallet{Config: config.Default(), Profile: p}
		if _, err := w.bridgeAddresses(42); !errors.Is(err, bridge.ErrNotAvailable) {
			t.Errorf("%+v: %v", p, err)
		}
	}
	w := &Wallet{Config: config.Default(), Profile: config.Profile{Address: "127.0.0.1:9090", Network: config.Testnet}}
	if _, err := w.bridgeAddresses(node.MainnetUUID); !errors.Is(err, bridge.ErrNotAvailable) {
		t.Errorf("mainnet's uuid on a test profile: %v", err)
	}
}
