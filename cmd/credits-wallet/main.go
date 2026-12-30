// Command credits-wallet is a terminal wallet for the CREDITS network that runs next to a node.
//
//	credits-wallet                      the terminal interface
//	credits-wallet status
//	credits-wallet account new|import|export|list
//	credits-wallet balance [account|address...]
//	credits-wallet send <account> <to> <amount> [--data TEXT] [--yes]
//	credits-wallet delegate|undelegate <account> <node> <amount> [--until DATE]
//	credits-wallet delegations <account|address>
//	credits-wallet tokens <account|address>
//	credits-wallet token info|send ...
//	credits-wallet history <account|address> [--tokens] [--csv FILE]
//	credits-wallet contract templates|new|compile|deploy|methods|info|get|call|pay|list ...
//	credits-wallet backup export|import FILE.dat
//
// See README.md and docs/spec.md.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"

	"github.com/CreditsCommunity/wallet/internal/config"
	"github.com/CreditsCommunity/wallet/internal/echo"
	"github.com/CreditsCommunity/wallet/internal/tui"
	"github.com/CreditsCommunity/wallet/internal/wallet"
)

// version is set at build time: -ldflags "-X main.version=..."
var version = "dev"

const usageText = `credits-wallet: a terminal wallet for the CREDITS network, next to a node.

usage: credits-wallet [global flags] [command] [arguments]

  (no command)                          the terminal interface
  status                                the node: last block, round, synced, network
  account new <name> [--words-file FILE | --show-words]
                                        create an account; on a terminal its 24-word phrase is
                                        shown once and checked; without one, the phrase goes to
                                        FILE (new, mode 600) or, with --show-words, the output;
                                        on a terminal it offers to save it to a file as well
                                        (default no; never in the data folder)
  account import <name> [file]          import a secret key (base58), a 24-word phrase or the
                                        official wallets' keys JSON; asks for it without a file
  account export <name> [--format encrypted|base58|official] [--out FILE]
  account export <name> --format node --out <node folder> [--replace]
                                        write the key as the node's NodePrivate.txt and
                                        NodePublic.txt (the node's identity follows its key);
                                        never over the node's key unless --replace, which keeps
                                        the old files as .bak-DATE; the node must be stopped
  account list                          the accounts and their addresses
  account address [name]                the account's address alone (to pipe into xclip -sel c,
                                        pbcopy or clip); without a name the node's key
  account node-key                      the node's key account (a node's wallet: started with
                                        the node's wallet.toml, node_key in the profile, or
                                        --node-key): its file, address, the node running
  account node-key repair [--out FOLDER] writes a missing or mismatching NodePublic.txt from the
                                        node's NodePrivate.txt (the node stopped)
  account node-key new [--out FOLDER] [--words-file FILE | --show-words]
                                        the node has no key yet: make it from a new 24-word
                                        phrase (shown and checked as for account new) and write
                                        it in the node's folder for the node's first start
  balance [account|address...]          CS balances (all accounts without arguments)
  send <account> <to> <amount> [--data TEXT] [--yes] [--wait SECONDS]
                                        sign and send CS, with optional user data (a text,
                                        public on the chain); on MAINNET it spends real CS
  delegate <account> <node> <amount> [--until DATE] [--yes]
                                        delegate CS to a node, without a time limit or until
                                        DATE (UTC: 2027-01-31, "2027-01-31 18:00" or RFC 3339)
  undelegate <account> <node> <amount> [--yes]
                                        withdraw CS from a delegation without a time limit
  delegations <account|address>         delegations made and received, with their expiry
  tokens <account|address>              every token held, with its contract address (the node's
                                        token cache; without it, found from the history)
  token info <token>                    a token: code, name, supply, decimals
  token balance <token> <account|address>
                                        one token balance, read from the contract
  token add <account> <token>           keep a token in the account's list (shown even at 0)
  token remove <account> <token>        take it off the list
  token send <account> <token> <to> <amount> [--yes]
                                        sign and send tokens: a call of the token's transfer()
  history <account|address> [--limit N] [--offset N] [--tokens] [--token ADDR]
          [--csv FILE [--force]]        CS transactions, or token transfers with --tokens; the
                                        CSV has both (--token adds a token not held any more)
  contract templates                    the example contracts (the node's samples/contracts)
  contract new <template> <file> [--force]
                                        write a template to a .java file
  contract compile <file.java>          compile through the node: errors with their line, or the
                                        classes and methods
  contract deploy <account> <file.java> [--yes]
                                        compile, sign and deploy; the address is saved in the
                                        account's local contract list; SPENDS CS ON MAINNET
  contract methods <contract>           methods with argument and return types (getter: @Getter)
  contract info <contract>              deployer, classes, state
  contract get <contract> <method> [args...] [--from ACCOUNT]
                                        run a method as a getter: free, nothing is signed or kept
  contract call <account> <contract> <method> [args...] [--yes]
                                        a signed call; arguments typed as the method declares
                                        (put -- before arguments that start with -)
  contract pay <account> <contract> <amount> [--data TEXT] [--yes]
                                        send CS to a contract: its payable() runs
  contract list <account|address>       contracts deployed by the account (node and local list)
  bridge status <account|address>       the USDC bridge: today's price range, csUSDC, CS to collect,
                                        own offers, buys in progress, operations not known yet
  bridge sell <account> <CS> <price> [--yes] [--wait SECONDS]
                                        offer CS for csUSDC at a price (csUSDC for one CS)
  bridge cancel <account> <offer>       take an offer back: its CS return
  bridge buy <account> <csUSDC> [--max-price P|any]
                                        buy CS from the cheapest offers, up to P (today's highest
                                        price without it); the rest comes back, the fee does not
  bridge collect <account>              receive the CS bought now, without waiting for the relayers
  bridge withdraw <account> <csUSDC> <0x address>
                                        move csUSDC to USDC on Polygon
  wallet                                the wallet password: set, accounts with an old password
  wallet migrate                        move the accounts that still have a password each under
                                        the wallet password (chosen now when there is none: it
                                        may be one of theirs); each other password asked once
  wallet password [--new-password-file FILE] | wallet password --abandon
                                        change the wallet password: every account re-encrypted
                                        under a new wallet key (an interrupted change finishes
                                        when the wallet is opened with the new password)
  backup export <FILE.dat>              every account in one file, with the wallet key and the
                                        token and contract lists, encrypted with the wallet
                                        password; never the node's key nor config.toml; a new
                                        file, mode 600, outside the data folder
  backup import <FILE.dat> [--rename-suffix S] [--yes] [--wallet-password-file FILE]
                                        asks the password of the wallet the backup comes from,
                                        lists the accounts and restores them once confirmed,
                                        under this wallet's password (asked if it differs): an
                                        address already here is skipped, a name taken by another
                                        address gets the suffix S (on a terminal, a typed name)
  config                                print an example configuration file
  version

global flags (anywhere on the line):
  --config FILE         configuration file (default: <data folder>/config.toml)
  --profile NAME        node profile of the configuration; "testnet" needs none: the community's test
                        network on this machine. Test networks have accounts of their own
  --node HOST:PORT      node API address (an address no profile declares counts as MAINNET)
  --history-node HOST:PORT
                        read the history from this remote full node (read-only, never used
                        to send); "local" for the node itself; default: the profile's
                        history_node
  --json                machine-readable output
  --password-file FILE  read the password from the first line of FILE (unattended use: the
                        password is on disk in clear, keep the file chmod 600)
  --node-key FILE       the node's key file (NodePrivate.txt) or folder: the wallet of that node,
                        its key the account "node" (else node_key in the profile, else
                        $CREDITS_WALLET_NODE_KEY; never guessed from the current folder)

data folder: $CREDITS_WALLET_HOME, or ~/.credits-wallet (Linux, macOS), %APPDATA%\credits-wallet (Windows)
`

type app struct {
	configPath   string
	profile      string
	nodeAddr     string
	historyNode  string
	json         bool
	passwordFile string
	nodeKey      string

	// openProfile opens the wallet on a profile (the interface changes network with it)
	openProfile func(config.Profile) (*wallet.Wallet, error)
	tui         bool                 // the terminal interface: it offers a found node key itself
	found       *wallet.FoundNodeKey // a node key in the current folder, not used
	w           *wallet.Wallet
	out         io.Writer
}

// globalFlags registers the flags every command accepts.
func (a *app) globalFlags(fs *flag.FlagSet) {
	fs.StringVar(&a.configPath, "config", "", "configuration file")
	fs.StringVar(&a.profile, "profile", "", "node profile")
	fs.StringVar(&a.nodeAddr, "node", "", "node API HOST:PORT")
	fs.StringVar(&a.historyNode, "history-node", "", "history from a remote full node HOST:PORT")
	fs.BoolVar(&a.json, "json", false, "JSON output")
	fs.StringVar(&a.passwordFile, "password-file", "", "password file")
	fs.StringVar(&a.nodeKey, "node-key", "", "the node's key file or folder")
}

// parse parses flags placed anywhere among the positional arguments; everything after "--" is
// positional (contract arguments that start with "-").
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var after []string
	for i, x := range args {
		if x == "--" {
			args, after = args[:i], args[i+1:]
			break
		}
	}
	pos, err := parseFlags(fs, args)
	return append(pos, after...), err
}

func parseFlags(fs *flag.FlagSet, args []string) ([]string, error) {
	var positional []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		if fs.NArg() == 0 {
			return positional, nil
		}
		positional = append(positional, fs.Arg(0))
		args = fs.Args()[1:]
	}
}

func newFlagSet(a *app, name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	a.globalFlags(fs)
	return fs
}

// open loads the configuration and the wallet.
func (a *app) open() error {
	dir, err := config.DataDir()
	if err != nil {
		return err
	}
	path, explicit := a.configPath, a.configPath != ""
	if !explicit {
		path = config.DefaultPath(dir)
	}
	cfg, err := config.Load(path, explicit)
	if err != nil {
		return err
	}
	p, err := cfg.Resolve(a.profile, a.nodeAddr)
	if err != nil {
		return err
	}
	if p, err = config.ResolveHistory(p, a.historyNode); err != nil {
		return err
	}
	cwd, _ := os.Getwd()
	// another profile chosen in the interface: --node-key is only for the one the wallet starts with
	a.openProfile = func(q config.Profile) (*wallet.Wallet, error) {
		flag := ""
		if q.Name == p.Name {
			q, flag = p, a.nodeKey
		}
		w := wallet.New(cfg, q, dir)
		var err error
		w.NodeKey, err = wallet.ResolveNodeKey(q, cfg.Path, flag, cwd)
		return w, err
	}
	if a.w, err = a.openProfile(p); err != nil {
		return err
	}
	// the node's key account is said with its address and file the first time it is read
	a.w.NodeKeyNotice = func(s string) { fmt.Fprintln(os.Stderr, s) }
	// what opening the wallet finds (an interrupted change, a migration's problems)
	a.w.Warn = func(s string) { fmt.Fprintln(os.Stderr, "warning:", echo.Terminal(s)) }
	// a node's key in the current folder is never used by itself: the interface offers it, the
	// commands say how to use it
	a.found = wallet.FindLocalNodeKey(cwd, dir, a.w.NodeKey, wallet.NodeKeyExplicitlyOff(p, a.nodeKey))
	if a.found != nil && !a.tui {
		fmt.Fprintln(os.Stderr, wallet.LocalNodeKeyHint(a.found))
	}
	if w := config.HomeWarning(); w != "" && os.Getenv("CREDITS_WALLET_HOME") == "" {
		fmt.Fprintln(os.Stderr, "warning:", w) // the data folder is in that home
	}
	for _, warning := range config.PermissionWarnings(dir, p.Network) {
		fmt.Fprintln(os.Stderr, "warning:", warning)
	}
	return nil
}

// printJSON writes v as indented JSON, with the runes a terminal could obey escaped (echo.JSON).
func (a *app) printJSON(v any) error {
	return writeJSON(a.out, v, "  ")
}

func writeJSON(w io.Writer, v any, indent string) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", indent)
	if err := enc.Encode(v); err != nil {
		return err
	}
	_, err := w.Write(echo.JSON(buf.Bytes()))
	return err
}

func main() {
	hardenProcess()
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	a := &app{out: os.Stdout}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	cmd := findCommand(args)
	if cmd == "help" || hasHelpFlag(args) {
		fmt.Print(usageText)
		return 0
	}
	if cmd == "version" {
		fmt.Println("credits-wallet", version)
		return 0
	}
	if cmd == "config" {
		fmt.Print(config.Example)
		return 0
	}

	// each command parses the whole line with its own flags
	err := a.dispatch(ctx, cmd, args)
	if err != nil {
		var u usageError
		if errors.As(err, &u) {
			fmt.Fprintf(os.Stderr, "credits-wallet: %s\n\n%s", echo.Terminal(err.Error()), usageText)
			return 2
		}
		var shown shownError
		if a.json && !errors.As(err, &shown) {
			_ = writeJSON(os.Stdout, map[string]string{"error": err.Error()}, "")
		}
		fmt.Fprintln(os.Stderr, "credits-wallet:", echo.Terminal(err.Error()))
		return 1
	}
	return 0
}

// valueFlags are the flags that take a value (the next argument, unless written --flag=value).
var valueFlags = map[string]bool{"config": true, "profile": true, "node": true, "password-file": true,
	"format": true, "out": true, "csv": true, "limit": true, "offset": true, "wait": true, "words-file": true,
	"history-node": true, "node-key": true, "data": true, "until": true, "token": true, "from": true, "rename-suffix": true, "max-price": true, "new-password-file": true, "wallet-password-file": true}

// findCommand returns the first argument that is neither a flag nor a flag's value.
func findCommand(args []string) string {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			if i+1 < len(args) {
				return args[i+1]
			}
			return ""
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			return arg
		}
		name := strings.TrimLeft(arg, "-")
		if !strings.Contains(name, "=") && valueFlags[name] {
			i++
		}
	}
	return ""
}

func hasHelpFlag(args []string) bool {
	for _, a := range args {
		if a == "-h" || a == "--help" || a == "-help" {
			return true
		}
	}
	return false
}

// shownError is an error whose details the command already printed as JSON.
type shownError struct{ error }

func (s shownError) Unwrap() error { return s.error }

type usageError struct{ msg string }

func (u usageError) Error() string { return u.msg }

func usagef(format string, args ...any) error { return usageError{fmt.Sprintf(format, args...)} }

func (a *app) dispatch(ctx context.Context, cmd string, args []string) error {
	switch cmd {
	case "":
		fs := newFlagSet(a, "tui")
		if _, err := parse(fs, args); err != nil {
			return usagef("%v", err)
		}
		a.tui = true
		if err := a.open(); err != nil {
			return err
		}
		a.w.NodeKeyNotice = nil // the interface shows it on its own screen
		a.w.Warn = nil          // and the warnings of the wallet's opening
		return tui.Run(a.w, a.found, a.openProfile)
	case "status":
		return a.cmdStatus(ctx, args)
	case "account":
		return a.cmdAccount(ctx, args)
	case "balance":
		return a.cmdBalance(ctx, args)
	case "send":
		return a.cmdSend(ctx, args)
	case "history":
		return a.cmdHistory(ctx, args)
	case "delegate", "undelegate":
		return a.cmdDelegate(ctx, cmd, args)
	case "delegations":
		return a.cmdDelegations(ctx, args)
	case "tokens":
		return a.cmdTokens(ctx, args)
	case "token":
		return a.cmdToken(ctx, args)
	case "contract":
		return a.cmdContract(ctx, args)
	case "bridge":
		return a.cmdBridge(ctx, args)
	case "backup":
		return a.cmdBackup(ctx, args)
	case "wallet":
		return a.cmdWallet(ctx, args)
	}
	return usagef("unknown command %s", echo.Quote(cmd))
}

// commandArgs parses a command's line with its flags and returns the positional arguments after
// the command words (skip: how many words name the command).
func (a *app) commandArgs(fs *flag.FlagSet, args []string, skip int) ([]string, error) {
	pos, err := parse(fs, args)
	if err != nil {
		return nil, usagef("%v", err)
	}
	if len(pos) < skip {
		return nil, usagef("missing arguments")
	}
	return pos[skip:], a.open()
}

func plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, word)
	}
	return fmt.Sprintf("%d %ss", n, word)
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// printable: see echo.Printable.
func printable(s string) string { return echo.Printable(s) }
