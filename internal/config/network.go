package config

import "path/filepath"

// A signed transaction names no network: one signed on a test network can be sent again on mainnet
// by whoever sees it. So the test networks have a folder of their own, with their own accounts,
// wallet password and lists, and a key is never in both (wallet.CheckKeyApart).

// TestFolder is the folder, inside the data folder, of the test and private networks.
const TestFolder = "testnet"

// NetworkDir is where a network's accounts and lists are: the data folder itself for mainnet, its
// folder TestFolder for the others. The configuration is always in the data folder.
func NetworkDir(dataDir string, n Network) string {
	if dataDir == "" || n.IsMainnet() {
		return dataDir
	}
	return filepath.Join(dataDir, TestFolder)
}

// builtin are the profiles that exist without a configuration: the community's test network as the
// bridge repository starts it on this machine (relayer/e2e/live.sh), and mainnet. The test
// network's node must say that it is not on mainnet, and no node's key is used there by itself.
func builtin() map[string]*Profile {
	return map[string]*Profile{
		"testnet": {Name: "testnet", Address: DefaultAddress, Diag: "127.0.0.1:9401", Network: Testnet,
			RequireNetworkUUID: true, NodeKey: NodeKeyOff},
		"mainnet": {Name: "mainnet", Address: DefaultAddress, Network: Mainnet},
	}
}

// profile is the profile of that name: the configuration's, or else a built-in one.
func (c *Config) profile(name string) (*Profile, bool) {
	if p, ok := c.Nodes[name]; ok {
		return p, true
	}
	p, ok := builtin()[name]
	return p, ok
}

// Choices are the profiles offered to the user: the configuration's, sorted, then the built-in
// ones it lacks (mainnet only when no profile is on mainnet).
func (c *Config) Choices() []Profile {
	var out []Profile
	mainnet := false
	for _, n := range c.ProfileNames() {
		out = append(out, *c.Nodes[n])
		mainnet = mainnet || c.Nodes[n].Network.IsMainnet()
	}
	b := builtin()
	if _, ok := c.Nodes["mainnet"]; !ok && !mainnet {
		out = append(out, *b["mainnet"])
	}
	if _, ok := c.Nodes["testnet"]; !ok {
		out = append(out, *b["testnet"])
	}
	return out
}
