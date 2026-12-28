package bridge

import (
	"errors"
	"testing"

	"github.com/CreditsCommunity/wallet/internal/keys"
)

func TestAddresses(t *testing.T) {
	for _, uuid := range []uint64{0, 1, 11024959585341937636} {
		if _, err := AddressesOf(uuid); !errors.Is(err, ErrNotAvailable) {
			t.Errorf("%d: %v", uuid, err)
		}
	}
	tok, exc := keys.Address(wallet(1)), keys.Address(wallet(2))
	v, usdc := "0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed", "0xfB6916095ca1df60bB79Ce92cE3Ea74c37c5d359"
	if a, err := (entry{tok, exc, v, usdc, "p"}).addresses(); err != nil || a.Vault != "0x5aaeb6053f3e94c9b9a09f33669435e7ef1beaed" {
		t.Error(a, err)
	}
	for _, bad := range []entry{{"", exc, v, usdc, ""}, {tok, tok, v, usdc, ""}, {tok, exc, "", usdc, ""}, {tok, exc, v, tok, ""}} {
		if _, err := bad.addresses(); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	// the compiled table must always be right
	for uuid := range networks {
		if _, err := AddressesOf(uuid); err != nil {
			t.Errorf("%d: %v", uuid, err)
		}
	}
}
