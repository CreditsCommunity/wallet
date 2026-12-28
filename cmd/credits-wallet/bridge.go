package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/CreditsCommunity/wallet/internal/bridge"
	"github.com/CreditsCommunity/wallet/internal/keys"
	"github.com/CreditsCommunity/wallet/internal/wallet"
)

const bridgeUsage = "bridge status|sell|cancel|buy|collect|withdraw <account> ..."

func (a *app) cmdBridge(ctx context.Context, args []string) error {
	fs := newFlagSet(a, "bridge")
	yes := fs.Bool("yes", false, "send without asking (scripts)")
	wait := fs.Int("wait", 120, "seconds to follow the operation in the bridge's contracts")
	maxPrice := fs.String("max-price", "", "buy: the highest price, or any")
	pos, err := a.commandArgs(fs, args, 1)
	if err != nil {
		return err
	}
	if len(pos) < 2 {
		return usagef(bridgeUsage)
	}
	cmd, account, rest := pos[0], pos[1], pos[2:]
	if *maxPrice != "" && cmd != "buy" {
		return usagef("--max-price is for bridge buy")
	}
	need := func(n int, usage string) error {
		if len(rest) != n {
			return usagef("bridge %s", usage)
		}
		return nil
	}
	var plan *wallet.SendPlan
	switch cmd {
	case "status":
		if err := need(0, "status <account|address>"); err != nil {
			return err
		}
		return a.bridgeStatus(ctx, account)
	case "sell":
		if err := need(2, "sell <account> <CS> <price>"); err != nil {
			return err
		}
		plan, err = a.w.PrepareBridgeSell(ctx, account, rest[0], rest[1])
	case "cancel":
		if err := need(1, "cancel <account> <offer>"); err != nil {
			return err
		}
		plan, err = a.w.PrepareBridgeCancel(ctx, account, rest[0])
	case "buy":
		if err := need(1, "buy <account> <csUSDC> [--max-price P|any]"); err != nil {
			return err
		}
		plan, err = a.w.PrepareBridgeBuy(ctx, account, rest[0], *maxPrice)
	case "collect":
		if err := need(0, "collect <account>"); err != nil {
			return err
		}
		plan, err = a.w.PrepareBridgeCollect(ctx, account)
	case "withdraw":
		if err := need(2, "withdraw <account> <csUSDC> <0x address>"); err != nil {
			return err
		}
		plan, err = a.w.PrepareBridgeWithdraw(ctx, account, rest[0], rest[1])
	default:
		return usagef(bridgeUsage)
	}
	if err != nil {
		return err
	}
	return a.sendBridge(ctx, plan, *yes, *wait)
}

func (a *app) sendBridge(ctx context.Context, plan *wallet.SendPlan, yes bool, wait int) error {
	pw, err := a.confirm(plan, yes)
	if err != nil {
		return err
	}
	op, res, err := a.w.SendBridge(ctx, plan, pw, time.Duration(wait)*time.Second)
	keys.Zero(pw)
	if err != nil {
		return err
	}
	if a.json {
		out := map[string]any{"account": plan.Account, "from": keys.Address(plan.From), "network": plan.Network,
			"operation": bridgeOpRow(op), "in_block": res.InBlock || !op.InBlock.IsZero()}
		if res.InBlock && res.Block > 0 { // the node's answer had them
			out["block"], out["fee_cs"] = res.Block, res.Fee.String()
		}
		if op.Outcome == wallet.OutcomeDone && op.Kind == wallet.KindBridgeWithdraw {
			out["claim_page"] = plan.Bridge.ClaimPage
		}
		if err := a.printJSON(out); err != nil {
			return err
		}
	}
	if op.Outcome != wallet.OutcomeDone {
		err := errors.New(bridgeOutcome(op))
		if a.json {
			return shownError{err}
		}
		return err
	}
	if a.json {
		return nil
	}
	fmt.Fprintln(a.out, bridgeOutcome(op))
	if op.Kind == wallet.KindBridgeWithdraw {
		fmt.Fprintf(a.out, "claim it on Polygon: %s\n", plan.Bridge.ClaimPage)
	}
	return nil
}

// bridgeOutcome says what became of an operation.
func bridgeOutcome(o *wallet.BridgeOp) string {
	switch o.Outcome {
	case wallet.OutcomeDone:
		switch o.Kind {
		case wallet.KindBridgeSell:
			return fmt.Sprintf("offer %d is open: %s CS at %s csUSDC", o.ID, o.CS, o.Price)
		case wallet.KindBridgeCancel:
			return fmt.Sprintf("offer %d is closed: the CS not sold are back in the account", o.ID)
		case wallet.KindBridgeBuy:
			return fmt.Sprintf("buy %d is registered, %s csUSDC after the fee: the relayers carry it out in some minutes, then 'bridge collect' receives the CS ('bridge status' shows them)", o.ID, o.Net)
		case wallet.KindBridgeCollect:
			return fmt.Sprintf("collected %s CS", o.CS)
		case wallet.KindBridgeWithdraw:
			return fmt.Sprintf("withdrawal %d is registered: %s csUSDC to %s", o.ID, o.Net, bridge.ShowEVM(o.To))
		}
	case wallet.OutcomeRefused:
		s := "the bridge refused the " + string(o.Kind) + ": nothing was moved but the network fee"
		if o.Kind == wallet.KindBridgeSell {
			s = "the bridge shows no such offer: it was refused and its CS came back, or it was bought whole meanwhile (check the balances)"
		}
		return s
	case wallet.OutcomeNotRecorded:
		return "the " + string(o.Kind) + " is in no block: it was not carried out"
	}
	s := "the outcome of the " + string(o.Kind) + " is not known yet: do not repeat it, 'bridge status' looks for it again"
	if o.Note != "" {
		s += " (" + oneLine(o.Note) + ")"
	}
	return s
}

type bridgeRow struct {
	Kind    wallet.Kind          `json:"kind"`
	Outcome wallet.BridgeOutcome `json:"outcome"`
	ID      *int64               `json:"id,omitempty"`
	Created time.Time            `json:"created"`
	InnerID int64                `json:"inner_id"`
	CS      string               `json:"cs,omitempty"`
	Price   string               `json:"price,omitempty"`
	Spend   string               `json:"csusdc,omitempty"`
	Net     string               `json:"csusdc_net,omitempty"`
	To      string               `json:"to,omitempty"`
	Note    string               `json:"note,omitempty"`
}

func bridgeOpRow(o *wallet.BridgeOp) bridgeRow {
	some := func(u bridge.Units) string {
		if u == 0 {
			return ""
		}
		return u.String()
	}
	r := bridgeRow{Kind: o.Kind, Outcome: o.Outcome, Created: o.Created, InnerID: o.InnerID, CS: some(o.CS), Price: some(o.Price),
		Spend: some(o.Spend), Net: some(o.Net), To: o.To, Note: o.Note}
	if o.ID >= 0 {
		r.ID = &o.ID
	}
	return r
}

// bridgeState is the bridge's state in a word, and what it means.
func bridgeState(s bridge.Status) (string, string) {
	switch {
	case !s.State.Normal || s.Band.Day < 0:
		return "not_started", "not started yet"
	case s.State.Blocked:
		return "blocked", "BLOCKED: no offers or buys; cancel, collect and withdraw work"
	case !s.PauseKnown:
		return "unknown", "the wallet could not read whether it is paused: buys and withdrawals are refused"
	case s.Pause == bridge.FullPause:
		return "paused", "PAUSED: no buys or withdrawals"
	case s.Pause == bridge.SinglePause:
		return "partly_paused", "PARTLY PAUSED: no buys, only small withdrawals"
	}
	return "open", "open"
}

func (a *app) bridgeStatus(ctx context.Context, account string) error {
	_, pub, err := a.w.Account(account)
	if err != nil {
		return err
	}
	b, err := a.w.Bridge(ctx, pub)
	if err != nil {
		return err
	}
	st, err := a.w.Node.Status(ctx)
	if err != nil {
		return err
	}
	ops, err := a.w.BridgeOps(pub, b.Exchange)
	if err != nil {
		return err
	}
	var recent []*wallet.BridgeOp // looked for now
	for _, o := range ops {
		if o.Outcome == wallet.OutcomeUnknown {
			if err := a.w.SettleBridgeOp(ctx, b, o); err != nil {
				fmt.Fprintln(os.Stderr, "warning: an operation could not be looked for:", printable(err.Error()))
			}
			recent = append(recent, o)
		}
	}
	v, err := b.View(ctx, st.HeadTime)
	if err != nil {
		return err
	}
	state, text := bridgeState(v.Status)
	band := v.Status.Band

	if a.json {
		type offer struct {
			ID    int64  `json:"id"`
			CS    string `json:"cs"`
			Price string `json:"price"`
			Mine  bool   `json:"mine"`
		}
		type buy struct {
			ID    int64     `json:"id"`
			Net   string    `json:"csusdc_net"`
			Price string    `json:"max_price"`
			At    time.Time `json:"at"`
		}
		offers, buys, rows := []offer{}, []buy{}, []bridgeRow{}
		for _, x := range v.Book.Asks {
			offers = append(offers, offer{x.ID, x.CS.String(), x.Price.String(), x.Owner.Equal(pub)})
		}
		for _, x := range v.Buys {
			buys = append(buys, buy{x.ID, x.Amount.String(), x.Price.String(), x.At.UTC()})
		}
		for _, o := range recent {
			rows = append(rows, bridgeOpRow(o))
		}
		out := map[string]any{"address": keys.Address(pub), "network": a.w.Profile.Network, "state": state,
			"price_reference": band.Ref.String(), "price_min": band.Floor.String(), "price_max": band.Ceil.String(),
			"csusdc": v.Balance.String(), "cs_to_collect": v.Claimable.String(), "offers": offers, "offers_complete": v.Book.Complete,
			"buys_in_progress": buys, "operations": rows}
		if v.Market != nil {
			out["last_price"], out["average_7d"] = v.Market.LastPrice.String(), v.Market.Average.String()
		}
		return a.printJSON(out)
	}

	o := a.out
	fmt.Fprintf(o, "%s\n", keys.Address(pub))
	fmt.Fprintf(o, "bridge      %s\n", text)
	fmt.Fprintf(o, "prices      %s to %s csUSDC for one CS today (reference %s)\n", band.Floor, band.Ceil, band.Ref)
	if v.Market != nil && v.Market.LastPrice > 0 {
		fmt.Fprintf(o, "last price  %s\n", v.Market.LastPrice)
	}
	fmt.Fprintf(o, "csUSDC      %s\n", v.Balance)
	fmt.Fprintf(o, "to collect  %s CS\n", v.Claimable)
	more := ""
	if !v.Book.Complete {
		more = " or more (not all could be read)"
	}
	fmt.Fprintf(o, "offers      %d%s, %d of this account\n", len(v.Book.Asks), more, len(v.Mine))
	for i, x := range v.Book.Asks {
		own := x.Owner.Equal(pub)
		if i >= 10 && !own {
			continue
		}
		fmt.Fprintf(o, "  %-6d %s CS at %s%s\n", x.ID, x.CS, x.Price, map[bool]string{true: "  (yours)"}[own])
	}
	for _, x := range v.Buys {
		fmt.Fprintf(o, "buy %d in progress: %s csUSDC, since %s\n", x.ID, x.Amount, x.At.UTC().Format("2006-01-02 15:04 MST"))
	}
	for _, x := range recent {
		fmt.Fprintf(o, "sent %s: %s\n", x.Created.Format("2006-01-02 15:04 MST"), printable(bridgeOutcome(x)))
	}
	return nil
}

// printBridgePlan is the bridge's part of the review.
func printBridgePlan(e io.Writer, p *wallet.SendPlan) {
	b := p.Bridge
	switch p.Kind {
	case wallet.KindBridgeSell:
		fmt.Fprintf(e, "  Offer    %s CS at %s csUSDC for one CS (accepted today: %s to %s)\n", b.CS, b.Price, b.Status.Band.Floor, b.Status.Band.Ceil)
		fmt.Fprintf(e, "           the CS leave the account now; 'bridge cancel' takes back what is not sold\n")
	case wallet.KindBridgeCancel:
		fmt.Fprintf(e, "  Offer    %d: %s CS come back\n", b.Ask, b.CS)
	case wallet.KindBridgeBuy:
		x := b.Estimate
		limit := "up to " + b.Price.String() + " csUSDC for one CS"
		if b.Price == 0 {
			limit = "at any price of today's range"
		}
		fmt.Fprintf(e, "  Spend    %s csUSDC, %s\n", b.Spend, limit)
		fmt.Fprintf(e, "  Bridge   fee %s csUSDC, paid even if nothing is bought\n", b.Fee)
		fmt.Fprintf(e, "  Estimate %s CS at %s on average, %s csUSDC back (offers can change before it runs)\n", x.CS, x.Average(), x.Back)
	case wallet.KindBridgeCollect:
		fmt.Fprintf(e, "  Collect  %s CS\n", b.CS)
	case wallet.KindBridgeWithdraw:
		fmt.Fprintf(e, "  Spend    %s csUSDC\n", b.Spend)
		fmt.Fprintf(e, "  Bridge   fee %s csUSDC\n", b.Fee)
		fmt.Fprintf(e, "  Receive  %s USDC on Polygon, to claim there (the claim costs a little POL)\n", b.Net)
		fmt.Fprintf(e, "  To       %s  (nobody can bring it back from a wrong address)\n", bridge.ShowEVM(b.To))
	}
	fmt.Fprintf(e, "  Contract %s\n", keys.Address(p.To))
	for _, w := range b.Warnings {
		fmt.Fprintf(e, "  WARNING  %s\n", w)
	}
}
