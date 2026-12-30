package bridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
)

const mainnetUUID uint64 = 11024959585341937636 // node.MainnetUUID

// maxTestFile bounds the file of the test networks' addresses.
const maxTestFile = 64 << 10

// TestAddressesOf is the bridge on a test network with that uuid, from the file its script writes:
// {"<network uuid>": {"token", "exchange", "vault", "usdc", "claim_page"}}. A test network made anew
// has another uuid and other addresses, so they cannot be compiled in. The file has no say on
// mainnet, nor on a network whose addresses are compiled in.
func TestAddressesOf(uuid uint64, path string) (a Addresses, err error) {
	if uuid == 0 || uuid == mainnetUUID {
		return Addresses{}, ErrNotAvailable
	}
	if _, compiled := networks[uuid]; compiled {
		return AddressesOf(uuid)
	}
	st, err := os.Stat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return Addresses{}, fmt.Errorf("%w: there is no file %s, which the test network's script writes", ErrNotAvailable, path)
	case err != nil:
		return Addresses{}, err
	case !st.Mode().IsRegular() || st.Size() > maxTestFile:
		return Addresses{}, fmt.Errorf("%s: not a file of the bridge's addresses", path)
	case runtime.GOOS != "windows" && st.Mode().Perm()&0o022 != 0:
		return Addresses{}, fmt.Errorf("%s can be changed by other users: refused (chmod go-w)", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Addresses{}, err
	}
	var file map[uint64]struct {
		Token, Exchange, Vault, USDC string
		ClaimPage                    string `json:"claim_page"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return Addresses{}, fmt.Errorf("%s: %w", path, err)
	}
	if _, ok := file[mainnetUUID]; ok {
		return Addresses{}, fmt.Errorf("%s: names mainnet: refused", path)
	}
	e, ok := file[uuid]
	if !ok {
		return Addresses{}, fmt.Errorf("%w: %s is of another network than the node's (uuid %d)", ErrNotAvailable, path, uuid)
	}
	if !strings.HasPrefix(e.ClaimPage, "https://") && !strings.HasPrefix(e.ClaimPage, "http://") {
		return Addresses{}, fmt.Errorf("%s: claim_page is not a web address", path)
	}
	if a, err = (entry{e.Token, e.Exchange, e.Vault, e.USDC, e.ClaimPage}).addresses(); err != nil {
		return Addresses{}, fmt.Errorf("%s: %w", path, err)
	}
	return a, nil
}
