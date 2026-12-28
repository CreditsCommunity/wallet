//go:build bridge_testnet

package bridge

import (
	"encoding/json"
	"fmt"
	"os"
)

const mainnetUUID uint64 = 11024959585341937636 // node.MainnetUUID

// TestFileVar names the file with the bridge's addresses on private networks:
// {"<network uuid>": {"token", "exchange", "vault", "usdc", "claim_page"}}. Only in builds with the
// tag bridge_testnet; CI checks that a release binary does not contain this name.
const TestFileVar = "CREDITS_WALLET_BRIDGE_TESTNET_FILE"

func init() { testNetworks = readTestNetworks }

func readTestNetworks() (map[uint64]entry, error) {
	path := os.Getenv(TestFileVar)
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var file map[uint64]struct {
		Token, Exchange, Vault, USDC string
		ClaimPage                    string `json:"claim_page"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	out := map[uint64]entry{}
	for uuid, e := range file {
		if uuid == mainnetUUID {
			return nil, fmt.Errorf("%s: names mainnet: refused", path)
		}
		out[uuid] = entry{e.Token, e.Exchange, e.Vault, e.USDC, e.ClaimPage}
	}
	return out, nil
}
