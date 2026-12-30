package wallet

import (
	"context"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CreditsCommunity/wallet/internal/config"
	"github.com/CreditsCommunity/wallet/internal/keys"
)

func onNetwork(home string, n config.Network) *Wallet {
	w := New(config.Default(), config.Profile{Name: string(n), Address: "127.0.0.1:1", Network: n}, home)
	w.KDF = keys.KDFParams{Name: "argon2id", Time: 1, MemoryKiB: keys.MinKDF.MemoryKiB, Threads: 1}
	return w
}

func apartKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	m, err := keys.NewMasterSeed()
	if err != nil {
		t.Fatal(err)
	}
	return keys.DeriveKey(&m)
}

// Accounts of mainnet and of the test networks never meet: other folders, other passwords, and a
// key of one is refused by the other.
func TestAccountsApart(t *testing.T) {
	home := t.TempDir()
	main, test, private := onNetwork(home, config.Mainnet), onNetwork(home, config.Testnet), onNetwork(home, config.Private)
	if main.Store.Dir != filepath.Join(home, "accounts") {
		t.Fatalf("mainnet's accounts moved to %s", main.Store.Dir)
	}
	mainKey, testKey := apartKey(t), apartKey(t)
	refused := func(err error, want string) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%v, want %q", err, want)
		}
	}
	if _, err := main.CreateAccount("savings", mainKey, []byte("main-pw")); err != nil {
		t.Fatal(err)
	}
	_, err := test.CreateAccount("copy", mainKey, []byte("test-pw"))
	refused(err, `already the mainnet account "savings"`)
	if _, err := test.CreateAccount("try", testKey, []byte("test-pw")); err != nil {
		t.Fatal(err)
	}
	_, err = main.CreateAccount("try", testKey, []byte("main-pw"))
	refused(err, `already the testnet account "try"`)

	if files, _, _ := main.Accounts(); len(files) != 1 || files[0].Name != "savings" {
		t.Errorf("mainnet: %+v", files)
	}
	if files, _, _ := private.Accounts(); len(files) != 1 || files[0].Name != "try" {
		t.Errorf("a private network shares the test networks' accounts: %+v", files)
	}
	if err := test.CheckWalletPassword([]byte("main-pw")); err == nil {
		t.Error("mainnet's password opens the test wallet")
	}
	_, _, err = test.Account("savings")
	refused(err, "is a mainnet account, and the wallet is on testnet")
	_, err = main.LoadAccount("try")
	refused(err, "it is a testnet account, and the wallet is on mainnet")

	// a key file copied by hand is refused before anything is asked to the node
	for _, f := range []string{"savings.json"} {
		data, err := os.ReadFile(filepath.Join(main.Store.Dir, f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(test.Store.Dir, f), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	_, err = test.start(context.Background(), "savings", KindTransfer)
	refused(err, "can be repeated on mainnet")

	// a file with the 24 words goes in neither folder
	if _, err := test.CheckRecoveryPath(filepath.Join(home, "words.txt")); err == nil {
		t.Error("the recovery file may go in the wallet's folder")
	}
}

// A backup is restored only where it comes from; one that does not say counts as mainnet's.
func TestBackupApart(t *testing.T) {
	home := t.TempDir()
	main, test := onNetwork(home, config.Mainnet), onNetwork(home, config.Testnet)
	backup := func(w *Wallet, pw string) *Backup {
		t.Helper()
		if _, err := w.CreateAccount("a", apartKey(t), []byte(pw)); err != nil {
			t.Fatal(err)
		}
		b, problems, err := w.CollectBackup(time.Now())
		if err != nil || len(problems) > 0 {
			t.Fatal(err, problems)
		}
		return b
	}
	ofMain, ofTest := backup(main, "main-pw"), backup(test, "test-pw")
	if ofMain.Network != "" || ofTest.Network != "testnet" {
		t.Fatalf("%q %q", ofMain.Network, ofTest.Network)
	}
	for _, c := range []struct {
		w    *Wallet
		b    *Backup
		good bool
	}{{main, ofMain, true}, {test, ofTest, true}, {main, ofTest, false}, {test, ofMain, false}} {
		if _, err := c.w.PlanRestore(c.b); (err == nil) != c.good {
			t.Errorf("backup %q on %s: %v", c.b.Network, c.w.Profile.Network, err)
		}
	}
}
