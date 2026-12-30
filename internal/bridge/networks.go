package bridge

import (
	"crypto/ed25519"
	"errors"
	"fmt"

	"github.com/CreditsCommunity/wallet/internal/keys"
)

// Addresses are the bridge's contracts on a network. They are compiled in, copied from the bridge's
// signed release: never typed, read from a node or taken from a token list.
type Addresses struct {
	Token    ed25519.PublicKey
	Exchange ed25519.PublicKey
	// Vault and USDC are contracts on Polygon (lower case): no withdrawal can go to them.
	Vault, USDC string
	// ClaimPage is the official page to claim a withdrawal that the relayers did not send.
	ClaimPage string
}

type entry struct{ token, exchange, vault, usdc, claimPage string }

// networks is keyed by the network's uuid. Empty: the bridge's contracts are not final.
var networks = map[uint64]entry{}

// testNetworks reads the addresses of a private network; set only in builds with the tag
// bridge_testnet, which releases never have (testnet.go).
var testNetworks func() (map[uint64]entry, error)

// ErrNotAvailable: this wallet knows no bridge on the network.
var ErrNotAvailable = errors.New("the bridge is not available on this network")

// AddressesOf is the bridge on the network with that uuid.
func AddressesOf(uuid uint64) (Addresses, error) {
	table := networks
	if testNetworks != nil {
		t, err := testNetworks()
		if err != nil {
			return Addresses{}, err
		}
		if _, compiled := networks[uuid]; !compiled {
			table = t
		}
	}
	e, ok := table[uuid]
	if !ok || uuid == 0 {
		return Addresses{}, ErrNotAvailable
	}
	return e.addresses()
}

func (e entry) addresses() (Addresses, error) {
	a := Addresses{ClaimPage: e.claimPage}
	var err error
	if a.Token, err = keys.ParseAddress(e.token); err != nil {
		return Addresses{}, fmt.Errorf("the bridge's Token: %w", err)
	}
	if a.Exchange, err = keys.ParseAddress(e.exchange); err != nil {
		return Addresses{}, fmt.Errorf("the bridge's Exchange: %w", err)
	}
	if a.Token.Equal(a.Exchange) {
		return Addresses{}, errors.New("the bridge's Token and Exchange have the same address")
	}
	if a.Vault, err = EVMAddress(e.vault); err != nil {
		return Addresses{}, fmt.Errorf("the bridge's vault: %w", err)
	}
	if a.USDC, err = EVMAddress(e.usdc); err != nil {
		return Addresses{}, fmt.Errorf("the USDC contract: %w", err)
	}
	return a, nil
}
