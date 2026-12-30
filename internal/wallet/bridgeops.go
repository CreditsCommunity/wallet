package wallet

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/CreditsCommunity/wallet/internal/bridge"
	"github.com/CreditsCommunity/wallet/internal/echo"
	"github.com/CreditsCommunity/wallet/internal/keys"
	"github.com/CreditsCommunity/wallet/internal/node"
	"github.com/CreditsCommunity/wallet/thrift/api"
)

// The journal of the bridge's operations: one file per operation in the data folder
// (bridge/<address>/<time>.json, mode 600, public data only), written before the transaction is
// sent. A transaction in a block is not a success, the contract runs afterwards, and an answer can be
// lost: so the outcome is always read from the contracts' state, and while it is unknown the wallet
// does not send another operation of the same kind.

// BridgeOutcome is what is known of an operation.
type BridgeOutcome string

const (
	OutcomeUnknown BridgeOutcome = "unknown"
	OutcomeDone    BridgeOutcome = "done"
	// OutcomeRefused: in a block, and the contracts' state does not show it. An offer whose number
	// was lost can also have been bought whole meanwhile: the texts say so.
	OutcomeRefused BridgeOutcome = "refused"
	// OutcomeNotRecorded: in no block long after it was sent.
	OutcomeNotRecorded BridgeOutcome = "not recorded"
)

const (
	// refusedAfter is how long after its block an operation that shows nowhere counts as refused.
	refusedAfter = 5 * time.Minute
	// notRecordedAfter is how long after sending a transaction in no block counts as not recorded.
	notRecordedAfter = 30 * time.Minute
)

// BridgeOp is an operation in the journal.
type BridgeOp struct {
	Kind     Kind         `json:"kind"`
	Exchange string       `json:"exchange"` // the bridge it was sent to
	Created  time.Time    `json:"created"`
	InnerID  int64        `json:"inner_id"`
	CS       bridge.Units `json:"cs,omitempty"`    // millionths, as all amounts here
	Price    bridge.Units `json:"price,omitempty"` // of an offer; the highest of a buy
	Spend    bridge.Units `json:"spend,omitempty"`
	Net      bridge.Units `json:"net,omitempty"`
	To       string       `json:"to,omitempty"` // Polygon address
	Ask      int64        `json:"ask,omitempty"`
	From     int64        `json:"from,omitempty"`  // the first id the new record can have
	Known    []int64      `json:"known,omitempty"` // the account's offers before
	Before   bridge.Units `json:"before,omitempty"`

	Outcome BridgeOutcome `json:"outcome"`
	// ID is the number of the offer, the buy or the withdrawal (-1: not known).
	ID int64 `json:"id"`
	// InBlock is the time of the node's last block when the transaction was first seen in one.
	InBlock time.Time `json:"in_block,omitzero"`
	Note    string    `json:"note,omitempty"` // why the send failed, as the node said

	path string
}

// ErrUnsettled: an earlier operation of the same kind has no known outcome yet.
var ErrUnsettled = errors.New("an earlier operation of this kind has no known outcome yet")

// BridgeDir is the folder of the journal.
func BridgeDir(dataDir string) string { return filepath.Join(dataDir, "bridge") }

func (w *Wallet) bridgeDir(account ed25519.PublicKey) string {
	return filepath.Join(BridgeDir(w.DataDir), keys.Address(account))
}

func (o *BridgeOp) save() error {
	data, err := json.MarshalIndent(o, "", "  ")
	if err != nil {
		return err
	}
	return writeListFile(filepath.Dir(o.path), o.path, data)
}

// BridgeOps reads the account's journal for a bridge, newest first. An entry that cannot be read is
// an error: it may be an operation without a known outcome.
func (w *Wallet) BridgeOps(account ed25519.PublicKey, exchange ed25519.PublicKey) ([]*BridgeOp, error) {
	dir := w.bridgeDir(account)
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []*BridgeOp
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, f.Name())
		data, err := readListFile(path)
		if err != nil {
			return nil, err
		}
		o := &BridgeOp{path: path}
		if err := json.Unmarshal(data, o); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if o.Exchange == keys.Address(exchange) {
			out = append(out, o)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Created.After(out[j].Created) })
	return out, nil
}

// newOp is the journal entry of a plan.
func (w *Wallet) newOp(p *SendPlan, exchange ed25519.PublicKey) *BridgeOp {
	b, now := p.Bridge, time.Now().UTC()
	return &BridgeOp{Kind: p.Kind, Exchange: keys.Address(exchange), Created: now, InnerID: p.InnerID, CS: b.CS, Price: b.Price, Spend: b.Spend,
		Net: b.Net, To: b.To, Ask: b.Ask, From: b.From, Known: b.Known, Before: b.Before, Outcome: OutcomeUnknown, ID: -1,
		path: filepath.Join(w.bridgeDir(p.From), fmt.Sprintf("%d-%d.json", now.UnixNano(), p.InnerID))}
}

// find looks for the operation in the contracts' state; it sets ID and tells whether it is there.
func (o *BridgeOp) find(ctx context.Context, b *Bridge) (bool, error) {
	switch o.Kind {
	case KindBridgeSell:
		if o.ID >= 0 { // Exchange returned it
			return true, nil
		}
		book, err := b.Book(ctx)
		if err != nil {
			return false, err
		}
		for _, a := range book.Of(b.Account) {
			if a.Price == o.Price && a.CS <= o.CS && !slices.Contains(o.Known, a.ID) {
				o.ID = a.ID
				return true, nil
			}
		}
		if !book.Complete {
			return false, errors.New("the wallet could not read all the offers")
		}
	case KindBridgeCancel:
		a, err := read(ctx, b, b.Exchange, bridge.ParseAsk, "getAsk", vLong(o.Ask))
		if err != nil {
			return false, err
		}
		o.ID = o.Ask
		return a == nil, nil
	case KindBridgeBuy:
		buys, err := b.buys(ctx, o.From)
		if err != nil {
			return false, err
		}
		for _, c := range buys {
			if c.Amount == o.Net && c.Price == o.Price {
				o.ID = c.ID
				return true, nil
			}
		}
	case KindBridgeCollect:
		c, err := b.claimable(ctx)
		if err != nil {
			return false, err
		}
		return c < o.Before, nil
	case KindBridgeWithdraw:
		list, err := b.withdrawals(ctx, o.From)
		if err != nil {
			return false, err
		}
		for _, c := range list {
			// the net can be more than reviewed: a bridge blocked meanwhile takes no fee
			if c.To == o.To && c.Net >= o.Net && c.Net <= o.Spend {
				o.ID = c.ID
				return true, nil
			}
		}
	default:
		return false, fmt.Errorf("unknown kind of operation %s", echo.Quote(string(o.Kind)))
	}
	return false, nil
}

// chainView is what the node knows of the account's transaction of an operation.
type chainView struct {
	head time.Time
	// recorded: it is in a block; absent: the node's list reaches past it and does not hold it
	recorded, absent bool
}

func (w *Wallet) chainView(ctx context.Context, account ed25519.PublicKey, innerID int64) (chainView, error) {
	st, err := w.Node.Status(ctx)
	if err != nil {
		return chainView{}, err
	}
	if !st.Synced {
		return chainView{}, fmt.Errorf("%w: %s", ErrNotSynced, st.Why)
	}
	const page = 100
	list, _, err := w.Node.Transactions(ctx, account, 0, page)
	if err != nil {
		return chainView{}, err
	}
	v := chainView{head: st.HeadTime, recorded: node.HasTransaction(list, account, innerID)}
	v.absent = !v.recorded && (len(list) < page || slices.ContainsFunc(list, func(s *api.SealedTransaction) bool {
		return s != nil && s.Trxn != nil && int64(s.Trxn.ID) < innerID && ed25519.PublicKey(s.Trxn.Source).Equal(account)
	}))
	return v, nil
}

// judge decides an operation that the contracts' state shows (found) or not.
func (o *BridgeOp) judge(found bool, v chainView) {
	if v.recorded && o.InBlock.IsZero() {
		o.InBlock = v.head.UTC()
	}
	switch {
	case found:
		o.Outcome = OutcomeDone
	case !o.InBlock.IsZero():
		if v.head.Sub(o.InBlock) >= refusedAfter {
			o.Outcome = OutcomeRefused
		}
	case v.absent && v.head.Sub(o.Created) >= notRecordedAfter:
		o.Outcome = OutcomeNotRecorded
	}
}

// SettleBridgeOp looks for the outcome of an operation and records it.
func (w *Wallet) SettleBridgeOp(ctx context.Context, b *Bridge, o *BridgeOp) error {
	if o.Outcome != OutcomeUnknown {
		return nil
	}
	// the chain first: what it shows as recorded, the state read after it can show too
	v, err := w.chainView(ctx, b.Account, o.InnerID)
	if err != nil {
		return err
	}
	found, err := o.find(ctx, b)
	if err != nil {
		return err
	}
	o.judge(found, v)
	return o.save()
}

// Describe says what became of an operation, on one line, safe for a terminal.
func (o *BridgeOp) Describe() string {
	switch o.Outcome {
	case OutcomeDone:
		switch o.Kind {
		case KindBridgeSell:
			return fmt.Sprintf("offer %d is open: %s CS at %s csUSDC", o.ID, o.CS, o.Price)
		case KindBridgeCancel:
			return fmt.Sprintf("offer %d is closed: the CS not sold are back in the account", o.ID)
		case KindBridgeBuy:
			return fmt.Sprintf("buy %d is registered, %s csUSDC after the fee: the relayers carry it out in some minutes, then send the CS to the account", o.ID, o.Net)
		case KindBridgeCollect:
			return fmt.Sprintf("collected %s CS", o.CS)
		case KindBridgeWithdraw:
			return fmt.Sprintf("withdrawal %d is registered: %s csUSDC to %s", o.ID, o.Net, bridge.ShowEVM(o.To))
		}
	case OutcomeRefused:
		if o.Kind == KindBridgeSell {
			return "the bridge shows no such offer: it was refused and its CS came back, or it was bought whole meanwhile (check the balances)"
		}
		return "the bridge refused the " + string(o.Kind) + ": nothing was moved but the network fee"
	case OutcomeNotRecorded:
		return "the " + string(o.Kind) + " is in no block: it was not carried out"
	}
	s := "the outcome of the " + string(o.Kind) + " is not known yet: do not repeat it, the wallet looks for it again"
	if o.Note != "" {
		s += " (" + echo.Terminal(strings.Join(strings.Fields(o.Note), " ")) + ")"
	}
	return s
}

// BridgeNow is what the bridge's screen and 'bridge status' show.
type BridgeNow struct {
	View      *BridgeView
	ClaimPage string
	Ops       []*BridgeOp // the journal, newest first
	Settled   []*BridgeOp // those that had no known outcome, looked for now
	Problems  []error     // why one of them could not be looked for
}

// BridgeNow reads the bridge for an account and looks for the operations without a known outcome.
func (w *Wallet) BridgeNow(ctx context.Context, account ed25519.PublicKey) (*BridgeNow, error) {
	b, err := w.Bridge(ctx, account)
	if err != nil {
		return nil, err
	}
	st, err := w.Node.Status(ctx)
	if err != nil {
		return nil, err
	}
	n := &BridgeNow{ClaimPage: b.ClaimPage}
	if n.Ops, err = w.BridgeOps(account, b.Exchange); err != nil {
		return nil, err
	}
	for _, o := range n.Ops {
		if o.Outcome == OutcomeUnknown {
			if err := w.SettleBridgeOp(ctx, b, o); err != nil {
				n.Problems = append(n.Problems, err)
			}
			n.Settled = append(n.Settled, o)
		}
	}
	n.View, err = b.View(ctx, st.HeadTime)
	return n, err
}

// unsettled refuses a new operation while an earlier one of the same kind has no known outcome.
func (w *Wallet) unsettled(ctx context.Context, b *Bridge, kind Kind) error {
	ops, err := w.BridgeOps(b.Account, b.Exchange)
	if err != nil {
		return err
	}
	for _, o := range ops {
		if o.Kind != kind || o.Outcome != OutcomeUnknown {
			continue
		}
		if err := w.SettleBridgeOp(ctx, b, o); err != nil {
			return fmt.Errorf("%w (%s, sent %s): %w", ErrUnsettled, o.Kind, o.Created.Format("2006-01-02 15:04 MST"), err)
		}
		if o.Outcome == OutcomeUnknown {
			return fmt.Errorf("%w (%s, sent %s): nothing was sent now, try again in some minutes", ErrUnsettled, o.Kind, o.Created.Format("2006-01-02 15:04 MST"))
		}
	}
	return nil
}

// SendBridge sends a bridge plan once and follows its outcome in the contracts' state, at most
// follow. With an outcome still unknown the error is nil and the operation says so.
func (w *Wallet) SendBridge(ctx context.Context, plan *SendPlan, password []byte, follow time.Duration) (*BridgeOp, SendResult, error) {
	return w.sendBridge(ctx, plan, func() (*api.Transaction, error) { return w.sign(plan, password) }, follow)
}

// SendBridgeUnlocked is SendBridge with the key of an unlocked session.
func (w *Wallet) SendBridgeUnlocked(ctx context.Context, plan *SendPlan, u *Unlocked, follow time.Duration) (*BridgeOp, SendResult, error) {
	return w.sendBridge(ctx, plan, func() (*api.Transaction, error) { return u.sign(w, plan) }, follow)
}

func (w *Wallet) sendBridge(ctx context.Context, plan *SendPlan, sign func() (*api.Transaction, error), follow time.Duration) (*BridgeOp, SendResult, error) {
	res := SendResult{InnerID: plan.InnerID}
	if plan.Bridge == nil || plan.Bridge.recheck == nil {
		return nil, res, errors.New("not an operation of the bridge")
	}
	if w.DataDir == "" {
		return nil, res, errors.New("no data folder for the bridge's journal: nothing was sent")
	}
	b, err := w.Bridge(ctx, plan.From)
	if err != nil {
		return nil, res, err
	}
	if err := w.unsettled(ctx, b, plan.Kind); err != nil {
		return nil, res, err
	}
	if err := plan.Bridge.recheck(ctx); err != nil {
		return nil, res, fmt.Errorf("nothing was sent: %w", err)
	}
	t, err := sign()
	if err != nil {
		return nil, res, err
	}
	op := w.newOp(plan, b.Exchange)
	if err := op.save(); err != nil {
		return nil, res, fmt.Errorf("the journal could not be written, nothing was sent: %w", err)
	}

	res, sendErr := w.sendSigned(ctx, plan, t, follow)
	if sendErr != nil {
		op.Note = sendErr.Error()
	}
	if plan.Kind == KindBridgeSell && sendErr == nil {
		if id, err := bridge.ParseAskID(res.Returned); err == nil {
			op.ID = id
		}
	}
	if err := op.save(); err != nil {
		return op, res, err
	}
	wait, cancel := context.WithTimeout(ctx, follow)
	defer cancel()
	for {
		err := w.SettleBridgeOp(wait, b, op)
		if op.Outcome != OutcomeUnknown {
			return op, res, nil
		}
		select {
		case <-wait.Done():
			// the last look failed or found nothing: the journal keeps it, and it is looked for again
			if err != nil && op.Note == "" {
				op.Note = err.Error()
			}
			return op, res, nil
		case <-time.After(2 * time.Second):
		}
	}
}

// BuyStage is how far a buy is.
type BuyStage int

const (
	BuyWaiting  BuyStage = iota // for the relayers
	BuyApplied                  // the relayers send the CS, the rest is on its way back
	BuyFinished                 // Token has settled it
)

// Buy reads how far a buy is, and what Exchange spent of it when it still knows (nil otherwise).
func (b *Bridge) Buy(ctx context.Context, id int64) (BuyStage, *bridge.Applied, error) {
	a, err := read(ctx, b, b.Exchange, bridge.ParseApplied, "getCreditApplied", vLong(id))
	if err != nil {
		return BuyWaiting, nil, err
	}
	c, err := read(ctx, b, b.Token, bridge.ParseCredit, "getCredit", vLong(id))
	if err != nil {
		return BuyWaiting, nil, err
	}
	switch {
	case c == nil || c.Residual == 0: // Token drops only settled ones
		return BuyFinished, a, nil
	case a != nil:
		return BuyApplied, a, nil
	}
	return BuyWaiting, nil, nil
}
