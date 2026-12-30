package wallet

import (
	"context"
	"testing"

	"github.com/CreditsCommunity/wallet/internal/config"
)

// Without the bridge on mainnet the node is asked nothing about it, and nothing is reported.
func TestNoBridgeHoldingOnMainnet(t *testing.T) {
	w := New(config.Default(), config.Profile{Address: "127.0.0.1:1", Network: config.Mainnet}, t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if h, err := w.bridgeHolding(ctx, make([]byte, 32)); h != nil || err != nil {
		t.Errorf("%+v %v", h, err)
	}
}
