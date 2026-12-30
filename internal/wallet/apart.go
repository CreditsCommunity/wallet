package wallet

import (
	"crypto/ed25519"
	"fmt"

	"github.com/CreditsCommunity/wallet/internal/config"
	"github.com/CreditsCommunity/wallet/internal/keys"
)

// networkGroup is "mainnet", or "testnet" for every other network: what keeps accounts apart.
func networkGroup(n config.Network) string {
	if n.IsMainnet() {
		return string(config.Mainnet)
	}
	return string(config.Testnet)
}

// apart is the key store of the other group: the test networks' for mainnet, mainnet's for them.
func (w *Wallet) apart() (keys.Store, string) {
	other := config.Mainnet
	if w.Profile.Network.IsMainnet() {
		other = config.Testnet
	}
	return keys.Store{Dir: config.AccountsDir(config.NetworkDir(w.Home, other))}, networkGroup(other)
}

// CheckKeyApart refuses a key that is already an account of the other group: a signed transaction
// names no network, so one signed on a test network can be sent again on mainnet.
func (w *Wallet) CheckKeyApart(pub ed25519.PublicKey) error {
	if w.Home == "" {
		return nil
	}
	store, group := w.apart()
	files, _, err := store.List()
	if err != nil {
		return fmt.Errorf("the %s accounts could not be compared: %w", group, err)
	}
	address := keys.Address(pub)
	for _, f := range files {
		if f.Public == address {
			return fmt.Errorf("this key is already the %s account %q: refused, a transaction signed on a test network can be repeated on mainnet; use a new account", group, f.Name)
		}
	}
	return nil
}

// checkBackupNetwork refuses a backup made on the other group. One that does not say (made before
// the networks were kept apart) counts as mainnet's.
func (w *Wallet) checkBackupNetwork(b *Backup) error {
	from := b.Network
	if from == "" {
		from = string(config.Mainnet)
	}
	if here := networkGroup(w.Profile.Network); from != here {
		return fmt.Errorf("this backup holds %s accounts, and the wallet is on %s: refused, their accounts are kept apart", from, here)
	}
	return nil
}
