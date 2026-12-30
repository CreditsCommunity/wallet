package wallet

import (
	"crypto/ed25519"
	"errors"
	"fmt"
	"os"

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

// CheckKeyApart refuses a key that is already an account of the other group, or the key of a node
// its profiles name: a signed transaction names no network, so one signed on a test network can be
// sent again on mainnet. On a test network, a mainnet key that cannot be read refuses every key;
// a damaged test key does not hold up mainnet.
func (w *Wallet) CheckKeyApart(pub ed25519.PublicKey) error {
	if w.Home == "" {
		return nil
	}
	store, group := w.apart()
	files, problems, err := store.List()
	if err != nil {
		return fmt.Errorf("the %s accounts could not be compared: %w", group, err)
	}
	address := keys.Address(pub)
	for _, f := range files {
		if f.Public == address {
			return fmt.Errorf("this key is already the %s account %q: refused, a transaction signed on a test network can be repeated on mainnet; use a new account", group, f.Name)
		}
	}
	nodeKeys, unread := w.apartNodeKeys()
	if path, ok := nodeKeys[address]; ok {
		return fmt.Errorf("this key is the %s node's (%s): refused, a transaction signed on a test network can be repeated on mainnet; use a new account", group, path)
	}
	if problems = append(problems, unread...); len(problems) > 0 && !w.Profile.Network.IsMainnet() {
		return fmt.Errorf("the key could not be compared with every %s key: refused: %w", group, errors.Join(problems...))
	}
	return nil
}

// apartNodeKeys are the addresses of the node's keys that the other group's profiles use, with
// their files, and why others could not be read. A node without a key yet has none.
func (w *Wallet) apartNodeKeys() (map[string]string, []error) {
	out := map[string]string{}
	if w.Config == nil {
		return out, nil
	}
	var problems []error
	for _, p := range w.Config.Choices() {
		if p.Network.IsMainnet() == w.Profile.Network.IsMainnet() {
			continue
		}
		nk, err := ResolveNodeKey(p, w.Config.Path, "", "")
		if err != nil {
			problems = append(problems, err)
		}
		if err != nil || nk == nil {
			continue
		}
		if _, err := os.Lstat(nk.Private); errors.Is(err, os.ErrNotExist) {
			continue
		}
		address, _, _, err := NodeKeyFileInfo(nk.Private)
		if err != nil {
			problems = append(problems, err)
			continue
		}
		out[address] = nk.Private
	}
	return out, problems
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
