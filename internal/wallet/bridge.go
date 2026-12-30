package wallet

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"strconv"
	"time"

	"github.com/CreditsCommunity/wallet/internal/amount"
	"github.com/CreditsCommunity/wallet/internal/bridge"
	"github.com/CreditsCommunity/wallet/internal/echo"
	"github.com/CreditsCommunity/wallet/internal/keys"
	"github.com/CreditsCommunity/wallet/internal/node"
	"github.com/CreditsCommunity/wallet/internal/tx"
	"github.com/CreditsCommunity/wallet/thrift/general"
)

// The USDC bridge (spec 5.7): offers of CS for csUSDC, buys, and withdrawals to Polygon, as calls
// of the bridge's Token and Exchange. Everything shown is read with free getters; every action is
// checked first (a refused call costs its fee), signed once, written to a local journal before it
// is sent, and confirmed from the contracts' state (bridgeops.go).

// BridgeMaxFee is the max fee signed for the bridge's calls, 0.1 CS: they cost about 0.0175 to 0.0262
// CS, and a wallet with csUSDC but little CS must be able to trade.
var BridgeMaxFee = amount.EncodeCommission(0.1)

// bridgeGet runs a getter of a contract as caller.
type bridgeGet func(ctx context.Context, contract ed25519.PublicKey, method string, params ...*general.Variant) (*general.Variant, error)

// Bridge is the bridge as seen by one account.
type Bridge struct {
	bridge.Addresses
	Account ed25519.PublicKey
	get     bridgeGet
}

// Bridge opens the bridge of the node's network for an account. A node that does not tell its
// network is taken for the declared one only on mainnet, as for every other send.
func (w *Wallet) Bridge(ctx context.Context, account ed25519.PublicKey) (*Bridge, error) {
	check, err := w.CheckNetwork(ctx)
	if err != nil {
		return nil, err
	}
	uuid := check.ID.UUID
	if !check.Confirmed && w.Profile.Network.IsMainnet() {
		uuid = node.MainnetUUID
	}
	a, err := w.bridgeAddresses(uuid)
	if err != nil {
		return nil, err
	}
	for _, c := range []ed25519.PublicKey{a.Token, a.Exchange} {
		if _, err := w.Node.Contract(ctx, c); err != nil {
			return nil, fmt.Errorf("the bridge's contract %s: %w", keys.Address(c), err)
		}
	}
	return &Bridge{Addresses: a, Account: account, get: func(ctx context.Context, contract ed25519.PublicKey, method string, params ...*general.Variant) (*general.Variant, error) {
		return w.Node.Get(ctx, tx.Getter(account, contract, method, params))
	}}, nil
}

// testBridgeFile is where the script of the community's test network (relayer/e2e/live.sh of the
// bridge's repository) writes the addresses, in the user's home.
var testBridgeFile = filepath.Join("credits-live", "wallet-testnet.json")

// bridgeAddresses are the bridge's contracts on the node's network: compiled in for mainnet; on a
// test network from its script's file, only with a node on this machine or on a private network.
func (w *Wallet) bridgeAddresses(uuid uint64) (bridge.Addresses, error) {
	if w.Profile.Network.IsMainnet() {
		return bridge.AddressesOf(uuid)
	}
	if !localNode(w.Profile.Address) {
		return bridge.Addresses{}, fmt.Errorf("%w: on a test network it needs a node on this machine or on a private network (an address like 127.0.0.1, 10.x or 192.168.x)", bridge.ErrNotAvailable)
	}
	path := ExpandHome(w.Profile.BridgeFile)
	switch {
	case path == "":
		home, err := UserHome()
		if err != nil {
			return bridge.Addresses{}, err
		}
		path = filepath.Join(home, testBridgeFile)
	case !filepath.IsAbs(path):
		path = filepath.Join(filepath.Dir(w.Config.Path), path) // like node_key
	}
	return bridge.TestAddressesOf(uuid, path)
}

// localNode tells whether HOST:PORT is this machine or an address of a private network. A name is
// not looked up: only localhost counts.
func localNode(address string) bool {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && (ip.Unmap().IsLoopback() || ip.Unmap().IsPrivate())
}

func vLong(n int64) *general.Variant    { return &general.Variant{VLong: &n} }
func vInt(n int32) *general.Variant     { return &general.Variant{VInt: &n} }
func vString(s string) *general.Variant { return &general.Variant{VString: &s} }
func vDecimal(u bridge.Units) *general.Variant {
	s := u.String()
	return &general.Variant{VBigDecimal: &s}
}

// read runs a getter and parses its text or decimal. A getter that fails on the node answers with
// status 0 and an error text, which the parser refuses.
func read[T any](ctx context.Context, b *Bridge, contract ed25519.PublicKey, parse func(string) (T, error), method string, params ...*general.Variant) (T, error) {
	var zero T
	v, err := b.get(ctx, contract, method, params...)
	if err != nil {
		return zero, fmt.Errorf("%s: %w", method, err)
	}
	var s string
	switch {
	case v != nil && v.VString != nil:
		s = *v.VString
	case v != nil && v.VBigDecimal != nil:
		s = *v.VBigDecimal
	default:
		return zero, fmt.Errorf("%s: %w: neither text nor a decimal", method, bridge.ErrAnswer)
	}
	out, err := parse(s)
	if err != nil {
		return zero, fmt.Errorf("%s: %w", method, err)
	}
	return out, nil
}

// next reads a counter (getNextCreditId, getNextWithdrawalId).
func (b *Bridge) next(ctx context.Context, method string) (int64, error) {
	v, err := b.get(ctx, b.Token, method)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", method, err)
	}
	if v == nil || v.VLong == nil && v.VLongBox == nil {
		return 0, fmt.Errorf("%s: %w: not a number", method, bridge.ErrAnswer)
	}
	n := v.VLong
	if n == nil {
		n = v.VLongBox
	}
	if *n < 0 {
		return 0, fmt.Errorf("%s: %w: %d", method, bridge.ErrAnswer, *n)
	}
	return *n, nil
}

// ---- reads -------------------------------------------------------------------------------------

// Status reads what decides which actions are open, at the time of the node's last block. A pause
// that cannot be read is no error: Status then says that it is unknown.
func (b *Bridge) Status(ctx context.Context, head time.Time) (bridge.Status, error) {
	var s bridge.Status
	var err error
	if s.State, err = read(ctx, b, b.Token, bridge.ParseTokenState, "getState"); err != nil {
		return s, err
	}
	if s.Band, err = read(ctx, b, b.Exchange, bridge.ParseBand, "getBand"); err != nil {
		return s, err
	}
	if p, err := read(ctx, b, b.Token, bridge.ParsePause, "getPause"); err == nil {
		s.Pause, s.PauseKnown = p.At(head), true
	}
	return s, nil
}

func (b *Bridge) balance(ctx context.Context) (bridge.Units, error) {
	return read(ctx, b, b.Token, bridge.ParseBalance, "balanceOf", vString(keys.Address(b.Account)))
}

func (b *Bridge) claimable(ctx context.Context) (bridge.Units, error) {
	return read(ctx, b, b.Exchange, bridge.ParseBalance, "getCsClaimable", vString(keys.Address(b.Account)))
}

const (
	pageOverlap = 10 // rows read again on the next page
	bookTries   = 3
)

// Book reads the open offers in overlapping pages. An offer that goes while the pages are read moves
// the later ones up by a row: when a page does not go on from the last one, the book is read again.
func (b *Bridge) Book(ctx context.Context) (bridge.Book, error) {
	var last bridge.Book
	for range bookTries {
		book, whole, err := b.readBook(ctx)
		if err != nil {
			return bridge.Book{}, err
		}
		if whole {
			return book, nil
		}
		last = book
	}
	return last, nil // it keeps moving: shown as incomplete
}

func (b *Bridge) readBook(ctx context.Context) (bridge.Book, bool, error) {
	var pages [][]bridge.Ask
	for from := 0; from < bridge.MaxAsks+bridge.PageSize; from += bridge.PageSize - pageOverlap {
		page, err := read(ctx, b, b.Exchange, bridge.ParseAsks, "getAsksFrom", vInt(int32(from)), vInt(bridge.PageSize))
		if err != nil {
			if len(pages) == 0 {
				return bridge.Book{}, false, err
			}
			return bridge.NewBook(pages, false), false, nil
		}
		if len(pages) > 0 && !joins(pages[len(pages)-1], page) {
			return bridge.NewBook(pages, false), false, nil
		}
		pages = append(pages, page)
		if len(page) < bridge.PageSize {
			return bridge.NewBook(pages, true), true, nil
		}
	}
	return bridge.NewBook(pages, false), false, nil
}

// joins tells whether page starts with the last pageOverlap offers of prev.
func joins(prev, page []bridge.Ask) bool {
	tail := prev[len(prev)-pageOverlap:]
	if len(page) < len(tail) {
		return false
	}
	for i, a := range tail {
		if page[i].ID != a.ID {
			return false
		}
	}
	return true
}

// scan reads the records from id to the newest, a page at a time.
func scan[T any](ctx context.Context, b *Bridge, method string, parse func(string) ([]T, error), id func(T) int64, from int64) ([]T, error) {
	var out []T
	for range 32 { // Token keeps 1,536 records at most
		page, err := read(ctx, b, b.Token, parse, method, vLong(from), vInt(bridge.PageSize))
		if err != nil {
			return nil, err
		}
		for _, r := range page {
			if id(r) < from {
				return nil, fmt.Errorf("%s: %w: record %d out of order", method, bridge.ErrAnswer, id(r))
			}
			from = id(r) + 1
		}
		out = append(out, page...)
		if len(page) < bridge.PageSize {
			return out, nil
		}
	}
	return nil, fmt.Errorf("%s: %w: too many records", method, bridge.ErrAnswer)
}

// buys are the account's buys Token keeps, from an id.
func (b *Bridge) buys(ctx context.Context, from int64) ([]bridge.Credit, error) {
	all, err := scan(ctx, b, "getCreditsFrom", bridge.ParseCredits, func(c bridge.Credit) int64 { return c.ID }, from)
	var mine []bridge.Credit
	for _, c := range all {
		if c.Kind == bridge.CreditBuy && b.Account.Equal(c.Wallet) {
			mine = append(mine, c)
		}
	}
	return mine, err
}

// withdrawals are the account's withdrawals Token keeps, from an id.
func (b *Bridge) withdrawals(ctx context.Context, from int64) ([]bridge.Burn, error) {
	all, err := scan(ctx, b, "getBurnsFrom", bridge.ParseBurns, func(c bridge.Burn) int64 { return c.ID }, from)
	var mine []bridge.Burn
	for _, c := range all {
		if c.Kind == bridge.BurnWithdrawal && b.Account.Equal(c.From) {
			mine = append(mine, c)
		}
	}
	return mine, err
}

// BridgeView is what the bridge's screen and 'bridge status' show.
type BridgeView struct {
	Status    bridge.Status
	Market    *bridge.Market // nil: could not be read
	Params    bridge.Params
	Balance   bridge.Units // csUSDC
	Claimable bridge.Units // CS to collect
	Book      bridge.Book
	Mine      []bridge.Ask
	Buys      []bridge.Credit // in progress
	Bought    map[int64]bool  // those of them that Exchange has carried out: the relayers send their CS
}

// View reads the screen's data.
func (b *Bridge) View(ctx context.Context, head time.Time) (*BridgeView, error) {
	v := &BridgeView{}
	var err error
	if v.Status, err = b.Status(ctx, head); err != nil {
		return nil, err
	}
	if v.Params, err = read(ctx, b, b.Token, bridge.ParseParams, "getParams"); err != nil {
		return nil, err
	}
	if v.Balance, err = b.balance(ctx); err != nil {
		return nil, err
	}
	if v.Claimable, err = b.claimable(ctx); err != nil {
		return nil, err
	}
	if v.Book, err = b.Book(ctx); err != nil {
		return nil, err
	}
	v.Mine = v.Book.Of(b.Account)
	if m, err := read(ctx, b, b.Exchange, bridge.ParseMarket, "getMarket"); err == nil {
		v.Market = &m
	}
	if _, v.Buys, err = b.openBuys(ctx); err != nil {
		return nil, err
	}
	v.Bought = map[int64]bool{}
	for _, c := range v.Buys {
		stage, _, err := b.Buy(ctx, c.ID)
		if err != nil {
			return nil, err
		}
		v.Bought[c.ID] = stage != BuyWaiting
	}
	return v, nil
}

// openBuys is Token's room for buys and the account's buys not settled yet.
func (b *Bridge) openBuys(ctx context.Context) (bridge.OpenCredits, []bridge.Credit, error) {
	open, err := read(ctx, b, b.Token, bridge.ParseOpenCredits, "getOpenCredits")
	if err != nil || open.Open == 0 {
		return open, nil, err
	}
	all, err := b.buys(ctx, 0)
	var mine []bridge.Credit
	for _, c := range all {
		if c.Residual > 0 {
			mine = append(mine, c)
		}
	}
	return open, mine, err
}

// ---- plans -------------------------------------------------------------------------------------

const (
	KindBridgeSell     Kind = "offer to sell CS"
	KindBridgeCancel   Kind = "cancel of an offer"
	KindBridgeBuy      Kind = "buy of CS"
	KindBridgeCollect  Kind = "collection of CS"
	KindBridgeWithdraw Kind = "withdrawal to Polygon"
)

// BridgePlan is the bridge's side of a plan: what the review shows and the journal keeps.
type BridgePlan struct {
	CS     bridge.Units // offered, coming back or collected
	Price  bridge.Units // of an offer, or the highest of a buy (0: any)
	Ask    int64        // the offer to cancel
	Spend  bridge.Units // csUSDC of a buy or a withdrawal, fee included
	Fee    bridge.Units // the bridge's fee in csUSDC
	Net    bridge.Units // csUSDC after the fee
	To     string       // the Polygon address
	Status bridge.Status
	// Estimate of a buy.
	Estimate *bridge.Estimate
	// Warnings the review must show.
	Warnings  []string
	ClaimPage string

	// From is the id the new buy or withdrawal gets at least; Known are the account's offers before.
	From  int64
	Known []int64
	// Before is the CS to collect before a collection.
	Before bridge.Units

	recheck func(context.Context) error
}

// BridgeNotes are the sentences the review of a bridge plan must say, besides its amounts and warnings.
func (p *SendPlan) BridgeNotes() []string {
	switch p.Kind {
	case KindBridgeSell:
		return []string{"The CS leave the account now. The offer stays until it is bought or you cancel it: you may wait long, or never find a buyer. It also waits on days whose range leaves its price out."}
	case KindBridgeCancel:
		return []string{"What is bought before the cancel runs is sold."}
	case KindBridgeBuy:
		return []string{"Others can trade first: the offers and the day's room can change."}
	case KindBridgeCollect:
		return []string{"You need not do this: the relayers send 0.1 CS or more to this account by themselves, usually in a minute or two, and less than that after about 30 days."}
	case KindBridgeWithdraw:
		return []string{"The csUSDC are destroyed now: this cannot be undone.",
			"The relayers send the USDC to that address, usually in a minute or two. Large withdrawals, or many on the same day, can wait 24 hours or longer.",
			"If they do not arrive, claim them on the bridge's page with any Polygon wallet and some POL: they always go to that address."}
	}
	return nil
}

func (w *Wallet) startBridge(ctx context.Context, account string, kind Kind) (*SendPlan, *Bridge, bridge.Status, error) {
	p, err := w.start(ctx, account, kind)
	if err != nil {
		return nil, nil, bridge.Status{}, err
	}
	p.MaxFee = BridgeMaxFee
	b, err := w.Bridge(ctx, p.From)
	if err != nil {
		return nil, nil, bridge.Status{}, err
	}
	s, err := b.Status(ctx, p.Status.HeadTime)
	if err != nil {
		return nil, nil, s, err
	}
	p.Bridge = &BridgePlan{Status: s, ClaimPage: b.ClaimPage}
	if p.NodeKey {
		p.Bridge.Warnings = append(p.Bridge.Warnings,
			"If a relayer runs with this wallet, run 'relayer ctl wallet-hold' first (30 minutes unless --for says otherwise).")
	}
	return p, b, s, nil
}

// bridgeCall completes the plan of a call. emits: the contract sends CS, whose fee the caller pays.
func (w *Wallet) bridgeCall(ctx context.Context, p *SendPlan, contract ed25519.PublicKey, emits bool, method string, types, args []string, params ...*general.Variant) (*SendPlan, error) {
	m := &general.MethodDescription{Name: method}
	for _, t := range types {
		m.Arguments = append(m.Arguments, &general.MethodArgument{Type: t})
	}
	p.To = contract
	p.Contract = &ContractPlan{Address: contract, Method: m, Params: params, Args: args}
	call := tx.ContractCall{Source: p.From, Contract: contract, Method: method, Params: params, InnerID: 1, MaxFee: p.MaxFee}
	if err := w.fee(ctx, p, call.Size()); err != nil {
		return nil, err
	}
	p.bridgeFee(emits)
	if err := p.need(p.MaxFee.Amount(), "a call of the bridge (the signed max fee, held while it runs)"); err != nil {
		return nil, err
	}
	return w.finish(ctx, p)
}

// bridgeFee turns the fee of one transaction into the estimate for a call: the call and its new
// state, and the transfer the contract emits.
func (p *SendPlan) bridgeFee(emits bool) {
	one := p.Fee
	p.Fee = one.Add(one)
	if emits {
		p.Fee = p.Fee.Add(one)
	}
}

// PrepareBridgeSell checks an offer of CS at a price: a CS transfer to Exchange with "ask|<price>".
func (w *Wallet) PrepareBridgeSell(ctx context.Context, account, csText, priceText string) (*SendPlan, error) {
	cs, err := bridge.ParseUnits(csText)
	if err != nil {
		return nil, err
	}
	price, err := bridge.ParseUnits(priceText)
	if err != nil {
		return nil, fmt.Errorf("price: %w", err)
	}
	p, b, s, err := w.startBridge(ctx, account, KindBridgeSell)
	if err != nil {
		return nil, err
	}
	book, err := b.Book(ctx)
	if err != nil {
		return nil, err
	}
	mine := book.Of(p.From)
	if err := s.CheckSell(cs, price, len(mine)); err != nil {
		return nil, err
	}
	bp := p.Bridge
	bp.CS, bp.Price = cs, price
	for _, a := range mine {
		bp.Known = append(bp.Known, a.ID)
	}
	if len(book.Asks) >= bridge.MaxAsks {
		if price >= book.Asks[len(book.Asks)-1].Price {
			return nil, fmt.Errorf("the book is full: only an offer below %s csUSDC is accepted now", book.Asks[len(book.Asks)-1].Price)
		}
		bp.Warnings = append(bp.Warnings, "The book is full: a cheaper offer can push yours out, and its CS come back.")
	}
	p.To, p.Amount, p.Data = b.Exchange, cs.Amount(), bridge.AskText(price)
	p.Contract = &ContractPlan{Address: b.Exchange}
	if err := w.fee(ctx, p, p.transfer().Size()); err != nil {
		return nil, err
	}
	p.bridgeFee(false)
	if err := p.need(p.Amount.Add(p.MaxFee.Amount()), "the offer with the signed max fee"); err != nil {
		return nil, err
	}
	bp.recheck = b.again(w, func(s bridge.Status) error { return s.CheckSell(cs, price, len(mine)) })
	return w.finish(ctx, p)
}

// again reads the bridge's state once more, just before signing, and repeats a check on it.
func (b *Bridge) again(w *Wallet, check func(bridge.Status) error) func(context.Context) error {
	return func(ctx context.Context) error {
		st, err := w.Node.Status(ctx)
		if err != nil {
			return err
		}
		s, err := b.Status(ctx, st.HeadTime)
		if err != nil {
			return err
		}
		return check(s)
	}
}

// PrepareBridgeCancel checks the cancel of one of the account's offers.
func (w *Wallet) PrepareBridgeCancel(ctx context.Context, account, idText string) (*SendPlan, error) {
	id, err := strconv.ParseInt(idText, 10, 64)
	if err != nil || id < 0 {
		return nil, fmt.Errorf("%s: not the number of an offer", echo.Quote(idText))
	}
	p, b, _, err := w.startBridge(ctx, account, KindBridgeCancel)
	if err != nil {
		return nil, err
	}
	mine := func(ctx context.Context) (bridge.Units, error) {
		a, err := read(ctx, b, b.Exchange, bridge.ParseAsk, "getAsk", vLong(id))
		switch {
		case err != nil:
			return 0, err
		case a == nil || a.ID != id:
			return 0, fmt.Errorf("there is no open offer %d: it was bought, cancelled or pushed out", id)
		case !a.Owner.Equal(p.From):
			return 0, fmt.Errorf("offer %d belongs to another wallet", id)
		}
		return a.CS, nil
	}
	if p.Bridge.CS, err = mine(ctx); err != nil {
		return nil, err
	}
	p.Bridge.Ask = id
	p.Bridge.recheck = func(ctx context.Context) error { _, err := mine(ctx); return err }
	return w.bridgeCall(ctx, p, b.Exchange, true, "cancelAsk", []string{"long"}, []string{idText}, vLong(id))
}

// PrepareBridgeBuy checks a buy: csUSDC to spend, fee included, and the highest price; an empty
// price is today's upper limit, "any" is no limit.
func (w *Wallet) PrepareBridgeBuy(ctx context.Context, account, usdcText, maxPriceText string) (*SendPlan, error) {
	spend, err := bridge.ParseUnits(usdcText)
	if err != nil {
		return nil, err
	}
	var price bridge.Units
	if maxPriceText != "" && maxPriceText != "any" {
		if price, err = bridge.ParseUnits(maxPriceText); err != nil {
			return nil, fmt.Errorf("highest price: %w", err)
		}
	}
	p, b, s, err := w.startBridge(ctx, account, KindBridgeBuy)
	if err != nil {
		return nil, err
	}
	if maxPriceText == "" {
		price = s.Band.Ceil
	}
	in := bridge.BuyInput{Amount: spend, MaxPrice: price}
	var claimable bridge.Units
	refresh := func(ctx context.Context) error {
		var err error
		if in.Params, err = read(ctx, b, b.Token, bridge.ParseParams, "getParams"); err != nil {
			return err
		}
		if in.DailyCap, err = read(ctx, b, b.Token, bridge.ParseDailyCap, "getVaultView"); err != nil {
			return err
		}
		if in.Balance, err = b.balance(ctx); err != nil {
			return err
		}
		if claimable, err = b.claimable(ctx); err != nil {
			return err
		}
		var mine []bridge.Credit
		if in.Open, mine, err = b.openBuys(ctx); err != nil {
			return err
		}
		in.Mine, in.Window = int64(len(mine)), nil
		if x, err := read(ctx, b, b.Exchange, bridge.ParseWindow, "getCreditWindow"); err == nil {
			in.Window = &x
		}
		return nil
	}
	if err := refresh(ctx); err != nil {
		return nil, err
	}
	if err := s.CheckBuy(in); err != nil {
		return nil, err
	}
	book, err := b.Book(ctx)
	if err != nil {
		return nil, err
	}
	e := bridge.EstimateBuy(book, s.Band, in.Params, p.From, spend, price, claimable)
	bp := p.Bridge
	bp.Spend, bp.Price, bp.Fee, bp.Net, bp.Estimate = spend, price, e.Fee, spend-e.Fee, &e
	warn := func(text string) { bp.Warnings = append(bp.Warnings, text) }
	if e.Nothing {
		warn("With the offers open now NOTHING would be bought, and the fee would be lost.")
	}
	if e.Incomplete {
		warn("The wallet could not read all the offers: the estimate is incomplete.")
	}
	if e.Own > 0 {
		warn(fmt.Sprintf("%s CS of the estimate are your own offers: you would buy from yourself and pay the fee.", e.Own))
	}
	if in.Window == nil {
		warn("The wallet could not read how much can still be bought today: if the 24-hour limit is reached, nothing is bought and the fee is lost.")
	}
	if ok, err := b.claimRoom(ctx, claimable, p.Status.HeadTime); err != nil {
		return nil, err
	} else if !ok {
		warn("Too many wallets have CS to collect: a wallet with nothing to collect may get NO place, buy nothing and lose the fee.")
	}
	if bp.From, err = b.next(ctx, "getNextCreditId"); err != nil {
		return nil, err
	}
	bp.recheck = func(ctx context.Context) error {
		return b.again(w, func(s bridge.Status) error {
			if err := refresh(ctx); err != nil {
				return err
			}
			if in.Params.SwapFee(spend) != e.Fee {
				return errors.New("the bridge's fee has changed: review the buy again")
			}
			if err := s.CheckBuy(in); err != nil {
				return err
			}
			book, err := b.Book(ctx)
			if err != nil {
				return err
			}
			// less than reviewed, or more of the account's own: that is another buy
			if now := bridge.EstimateBuy(book, s.Band, in.Params, p.From, spend, price, claimable); now.CS < e.CS || now.Own > e.Own {
				return errors.New("the offers have changed: review the buy again")
			}
			return nil
		})(ctx)
	}
	return w.bridgeCall(ctx, p, b.Token, false, "toExchange", []string{"java.math.BigDecimal", "java.math.BigDecimal"},
		[]string{spend.String(), price.String()}, vDecimal(spend), vDecimal(price))
}

// claimRoom tells whether Exchange can keep the bought CS for the account.
func (b *Bridge) claimRoom(ctx context.Context, claimable bridge.Units, at time.Time) (bool, error) {
	c, err := read(ctx, b, b.Exchange, bridge.ParseClaims, "getBounds")
	if err != nil {
		return false, err
	}
	if bridge.ClaimRoom(claimable, c, nil, at) {
		return true, nil
	}
	for from := int64(0); from < c.Used; from += bridge.PageSize {
		page, err := read(ctx, b, b.Exchange, bridge.ParseClaimList, "getClaims", vInt(int32(from)), vInt(bridge.PageSize))
		if err != nil {
			return false, err
		}
		if bridge.ClaimRoom(claimable, c, page, at) {
			return true, nil
		}
	}
	return false, nil
}

// PrepareBridgeCollect checks the collection of bought CS.
func (w *Wallet) PrepareBridgeCollect(ctx context.Context, account string) (*SendPlan, error) {
	p, b, _, err := w.startBridge(ctx, account, KindBridgeCollect)
	if err != nil {
		return nil, err
	}
	check := func(ctx context.Context) error {
		var err error
		if p.Bridge.Before, err = b.claimable(ctx); err != nil {
			return err
		}
		return bridge.CheckCollect(p.Bridge.Before)
	}
	if err := check(ctx); err != nil {
		return nil, err
	}
	p.Bridge.CS, p.Bridge.recheck = p.Bridge.Before, check
	return w.bridgeCall(ctx, p, b.Exchange, true, "claimCs", nil, nil)
}

// PrepareBridgeWithdraw checks a withdrawal of csUSDC, fee included, to a Polygon address.
func (w *Wallet) PrepareBridgeWithdraw(ctx context.Context, account, usdcText, evmText string) (*SendPlan, error) {
	spend, err := bridge.ParseUnits(usdcText)
	if err != nil {
		return nil, err
	}
	if _, err := bridge.EVMAddress(evmText); err != nil {
		return nil, err
	}
	p, b, s, err := w.startBridge(ctx, account, KindBridgeWithdraw)
	if err != nil {
		return nil, err
	}
	to, err := bridge.EVMAddress(evmText, b.Vault, b.USDC)
	if err != nil {
		return nil, err
	}
	var params bridge.Params
	check := func(ctx context.Context, s bridge.Status) error {
		var err error
		if params, err = read(ctx, b, b.Token, bridge.ParseParams, "getParams"); err != nil {
			return err
		}
		dailyCap, err := read(ctx, b, b.Token, bridge.ParseDailyCap, "getVaultView")
		if err != nil {
			return err
		}
		balance, err := b.balance(ctx)
		if err != nil {
			return err
		}
		return s.CheckWithdraw(spend, balance, dailyCap, params)
	}
	if err := check(ctx, s); err != nil {
		return nil, err
	}
	bp := p.Bridge
	bp.Spend, bp.To, bp.Fee = spend, to, params.WithdrawalFee(spend, s.State.Blocked)
	bp.Net = spend - bp.Fee
	if bp.From, err = b.next(ctx, "getNextWithdrawalId"); err != nil {
		return nil, err
	}
	bp.recheck = func(ctx context.Context) error {
		return b.again(w, func(s bridge.Status) error {
			if err := check(ctx, s); err != nil {
				return err
			}
			if params.WithdrawalFee(spend, s.State.Blocked) != bp.Fee {
				return errors.New("the bridge's fee has changed: review the withdrawal again")
			}
			return nil
		})(ctx)
	}
	return w.bridgeCall(ctx, p, b.Token, false, "burnForEvm", []string{"java.math.BigDecimal", "java.lang.String"},
		[]string{spend.String(), to}, vDecimal(spend), vString(to))
}
