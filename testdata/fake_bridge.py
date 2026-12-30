"""The USDC bridge's Token and Exchange for fake_node.py (--bridge FILE): enough of their rules to
test the wallet's commands. FILE is a JSON scenario read again at every call, so a test can change it
between two commands:
  token, exchange   the contracts' addresses (base58)
  blocked           true: the bridge is blocked
  pause             0 none, 1 single, 2 full, or "unreadable" (what a node answers for a failed getter)
  refuse            true: a transaction is recorded and does nothing, as when a contract throws
  lost_answer       true: it works, but the node answers "in progress", without a result
  hold              true: no relayer carries out the buys
  deliver           true: the relayers send the bought CS to their buyers, before the next getter
  offers_gone       true: the book is empty, as when others bought everything
  claims            the used places of Exchange's table of CS to collect
  ledger            true (from the start): CS balances move with the offers and the collections, each
                    transaction costs 0.01748 CS, everybody starts with 1,000 CS, and there are no offers
Amounts are whole millionths."""
import json
import time
from decimal import Decimal

import base58

FLOOR, CEIL, REF = 9_500, 12_000, 10_000
ONE = 1_000_000


def dec(units):
    return f"{units // ONE}.{units % ONE:06d}"


def units(text):
    value = Decimal(text) * ONE
    if value != int(value) or value < 0:
        raise ValueError(f"{text}: not an amount of at most six decimals")
    return int(value)


class Refused(Exception):
    pass


class FakeBridge:
    def __init__(self, path, general):
        self.path, self.general = path, general
        self.csusdc = {}  # by public key; everybody starts with 500
        self.asks = [[0, b"\x07" * 32, 10_000, 400 * ONE], [1, b"\x07" * 32, 11_000, 1_000 * ONE]]
        self.next_ask = 2
        self.cs = None  # by public key, with a ledger only
        if self.scenario().get("ledger"):
            self.cs, self.asks, self.next_ask = {}, [], 0
        self.credits, self.applied, self.burns, self.claimable = [], {}, [], {}
        self.token = base58.b58decode(self.scenario()["token"])
        self.exchange = base58.b58decode(self.scenario()["exchange"])

    def scenario(self):
        with open(self.path) as f:
            return json.load(f)

    def owns(self, address):
        return address in (self.token, self.exchange)

    def balance(self, key):
        return self.csusdc.setdefault(key, 500 * ONE)

    def cs_balance(self, key):
        """The CS of an account, 100 without a ledger."""
        return 100 * ONE if self.cs is None else self.cs.setdefault(key, 1_000 * ONE)

    def move_cs(self, key, change):
        if self.cs is not None:
            self.cs[key] = self.cs_balance(key) + change

    # ---- getters: text, or a Variant

    def get(self, contract, method, params):
        if self.scenario().get("deliver"):
            for key, cs in self.claimable.items():
                self.claimable[key] = 0
                self.move_cs(key, cs)
        name = ("token_" if contract == self.token else "exchange_") + method
        if not hasattr(self, name):
            return self.general.Variant(v_string="Credits Node error: Failure: no such method")
        out = getattr(self, name)(self.scenario(), *params)
        return out if isinstance(out, self.general.Variant) else self.general.Variant(v_string=out)

    def page(self, rows, start, count):
        return "\n".join(rows[start.v_int if start.v_int is not None else start.v_long:][:count.v_int])

    def ask_text(self, a):
        return f"{a[0]}|{base58.b58encode(a[1]).decode()}|{dec(a[2])}|{dec(a[3])}|1700000000000"

    def book(self):
        return sorted(self.asks, key=lambda a: (a[2], a[0]))

    def token_getState(self, s):
        return f"3|{int(bool(s.get('blocked')))}|0|1|3|1699999200000|0"

    def token_getPause(self, s):
        level = s.get("pause", 0)
        if level == "unreadable":
            return "Credits Node error: Failure: "
        node, now = "0x" + "ab" * 32, int(time.time() * 1000)
        return ["0|0|-1|-1|-1|-1", f"1|1|{node}|-1|{now}|-1", f"2|1|{node}|{node}|{now}|{now + 3_600_000}"][level]

    def token_getParams(self, s):
        return "0.050000|5.000000|0.001000|1000.000000|0.005000"

    def token_getVaultView(self, s):
        return "472222|0|0|20000000000|4000000000|0|0|0|1700000000000"

    def token_balanceOf(self, s, who):
        return self.general.Variant(v_big_decimal=dec(self.balance(base58.b58decode(who.v_string))))

    def token_getOpenCredits(self, s):
        return f"{sum(c[4] > 0 for c in self.credits)}|256|8"

    def credit_text(self, i):
        wallet, amount, price, at, residual = self.credits[i]
        return f"{i}|0|0x{wallet.hex()}|{amount}|{price}|{at}|{residual}"

    def token_getCredit(self, s, i):
        return self.credit_text(i.v_long) if i.v_long < len(self.credits) else ""

    def token_getCreditsFrom(self, s, start, count):
        return self.page([self.credit_text(i) for i in range(len(self.credits))], start, count)

    def token_getBurnsFrom(self, s, start, count):
        return self.page([f"{i}|0|0x{w.hex()}|{to}|{net}|0x{'0' * 64}|0x{'0' * 40}|1700000000000"
                          for i, (w, to, net) in enumerate(self.burns)], start, count)

    def token_getNextCreditId(self, s):
        return self.general.Variant(v_long=len(self.credits))

    def token_getNextWithdrawalId(self, s):
        return self.general.Variant(v_long=len(self.burns))

    def exchange_getBand(self, s):
        return f"20000|{dec(REF)}|{dec(FLOOR)}|{dec(CEIL)}"

    def exchange_getMarket(self, s):
        return f"{dec(REF)}|{dec(FLOOR)}|{dec(CEIL)}|20000|{dec(10_100)}|{dec(0)}"

    def exchange_getAsksFrom(self, s, start, count):
        return self.page([] if s.get("offers_gone") else [self.ask_text(a) for a in self.book()], start, count)

    def exchange_getAsk(self, s, i):
        return next((self.ask_text(a) for a in self.asks if a[0] == i.v_long), "")

    def exchange_getCsClaimable(self, s, who):
        return self.general.Variant(v_big_decimal=dec(self.claimable.get(base58.b58decode(who.v_string), 0)))

    def exchange_getBounds(self, s):
        return f"{len(self.asks)}/1000|{s.get('claims', 1)}/1024|0/512|0/256|0/4|0/256"

    def exchange_getClaims(self, s, start, count):
        now = int(time.time() * 1000)
        rows = [f"{base58.b58encode(bytes([9]) * 30 + i.to_bytes(2, 'big')).decode()}|5.000000|{now}"
                for i in range(s.get("claims", 1))]
        return self.page(rows, start, count)

    def exchange_getCreditWindow(self, s):
        return "0.000000|200000.000000"

    def exchange_getCreditApplied(self, s, i):
        if i.v_long not in self.applied:
            return ""
        amount, spent = self.applied[i.v_long]
        return f"{dec(amount)}|{dec(spent)}|10|12"

    # ---- transactions

    def run(self, source, contract, method, params, cs=0, data=""):
        """Runs a signed transaction: (what it returned, or None when the contract refused; note)."""
        s = self.scenario()
        self.move_cs(source, -17_480)
        if s.get("refuse"):
            return None, "refused as the scenario asks"
        try:
            return self.act(s, source, contract, method, params, cs, data), ""
        except (Refused, ValueError) as e:
            return None, str(e)

    def act(self, s, source, contract, method, params, cs, data):
        v = self.general.Variant
        exchange = contract == self.exchange
        if exchange and method == "" and data.startswith("ask|"):
            price = units(data[4:])
            if s.get("blocked") or cs < 10 * ONE or not FLOOR <= price <= CEIL:
                raise Refused("offer outside the rules")
            self.asks.append([self.next_ask, source, price, cs])
            self.move_cs(source, -cs)
            self.next_ask += 1
            return v(v_string=f"ask {self.next_ask - 1}")
        if exchange and method == "cancelAsk" and len(params) == 1 and params[0].v_long is not None:
            mine = [a for a in self.asks if a[0] == params[0].v_long and a[1] == source]
            if not mine:
                raise Refused("no such offer")
            self.asks.remove(mine[0])
            self.move_cs(source, mine[0][3])
            return v(v_void=0)
        if exchange and method == "claimCs" and not params:
            if self.claimable.get(source, 0) < ONE:
                raise Refused("nothing to collect")
            self.move_cs(source, self.claimable[source])
            self.claimable[source] = 0
            return v(v_void=0)
        if contract == self.token and method == "toExchange" and len(params) == 2:
            amount, price = units(params[0].v_big_decimal), units(params[1].v_big_decimal)
            fee = max((amount * 1_000 + ONE - 1) // ONE, 50_000)
            if s.get("blocked") or s.get("pause") or amount > self.balance(source):
                raise Refused("buy outside the rules")
            self.csusdc[source] -= amount
            self.credits.append([source, amount - fee, price, int(time.time() * 1000), amount - fee])
            if not s.get("hold"):
                self.relay(len(self.credits) - 1)
            return v(v_void=0)
        if contract == self.token and method == "burnForEvm" and len(params) == 2:
            amount, to = units(params[0].v_big_decimal), params[1].v_string
            fee = 0 if s.get("blocked") else max(50_000, amount * 5_000 // ONE)
            if s.get("pause") == 2 or amount < 5 * ONE or amount > self.balance(source) or to != to.lower():
                raise Refused("withdrawal outside the rules")
            self.csusdc[source] -= amount
            self.burns.append((source, to, amount - fee))
            return v(v_void=0)
        raise Refused(f"no method {method} with these arguments")

    def relay(self, i):
        """What the relayers do with a buy: Exchange fills it, Token gives back the rest."""
        buyer, amount, price, _, _ = self.credits[i]
        left, bought = amount, 0
        for a in self.book():
            quantity = min(left * ONE // a[2], a[3])
            if a[2] > (price or CEIL) or quantity <= 0:
                break
            cost = -(-quantity * a[2] // ONE)
            left -= cost
            self.csusdc[a[1]] = self.balance(a[1]) + cost
            bought += quantity
            a[3] -= quantity
        self.asks = [a for a in self.asks if a[3] > 0]
        self.claimable[buyer] = self.claimable.get(buyer, 0) + bought
        self.applied[i] = (amount, amount - left)
        self.credits[i][4] = 0
        self.csusdc[buyer] += left
