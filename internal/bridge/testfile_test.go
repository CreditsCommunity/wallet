package bridge

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/CreditsCommunity/wallet/internal/keys"
)

// The file of a test network's addresses: only for that network, never for mainnet.
func TestTestAddresses(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil { // the folder of the bridge's addresses
		t.Fatal(err)
	}
	path := filepath.Join(dir, "wallet-testnet.json")
	good := fmt.Sprintf(`{"token":%q,"exchange":%q,"vault":"0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed","usdc":"0xfB6916095ca1df60bB79Ce92cE3Ea74c37c5d359","claim_page":"http://127.0.0.1:8640/claim/"}`,
		keys.Address(wallet(1)), keys.Address(wallet(2)))
	write := func(text string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
	}
	refused := func(uuid uint64, why string) {
		t.Helper()
		if _, err := TestAddressesOf(uuid, path); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%d: got %v, want %q", uuid, err, why)
		}
	}
	refused(42, "there is no file")
	write(`{"42":`+good+`}`, 0o600)
	if a, err := TestAddressesOf(42, path); err != nil || a.ClaimPage != "http://127.0.0.1:8640/claim/" {
		t.Error(a, err)
	}
	refused(43, "another network")
	for _, uuid := range []uint64{0, mainnetUUID} {
		if _, err := TestAddressesOf(uuid, path); !errors.Is(err, ErrNotAvailable) {
			t.Errorf("%d: %v", uuid, err)
		}
	}
	write(fmt.Sprintf(`{"42":%s,"%d":%s}`, good, mainnetUUID, good), 0o600)
	refused(42, "names mainnet")
	if _, err := TestAddressesOf(mainnetUUID, path); !errors.Is(err, ErrNotAvailable) {
		t.Errorf("mainnet from a file: %v", err)
	}
	write(`{"42":`+strings.Replace(good, "http://", "file://", 1)+`}`, 0o600)
	refused(42, "not a web address")
	write(`{"42":`+strings.Replace(good, "/claim/", `/\u001b[2J`, 1)+`}`, 0o600)
	refused(42, "not a web address")
	write(`{"42":{}}`, 0o600)
	refused(42, path)
	write(`{`, 0o600)
	refused(42, path)
	write(strings.Repeat(" ", maxTestFile+1), 0o600)
	refused(42, "larger than")
	if runtime.GOOS != "windows" {
		write(`{"42":`+good+`}`, 0o622)
		refused(42, "other users")
	}
}
