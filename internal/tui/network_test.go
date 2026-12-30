package tui

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/CreditsCommunity/wallet/internal/config"
	"github.com/CreditsCommunity/wallet/internal/wallet"
)

// [N] goes from mainnet to the test network: the wallet locks, the program ends, and the next one
// starts with nothing of the first network.
func TestChooseNetwork(t *testing.T) {
	m, _, addr := lockModel(t)
	typeText(m, "N")
	if m.screen != nil {
		t.Fatal("a network screen that can open nothing")
	}
	fail := true
	m.openProfile = func(p config.Profile) (*wallet.Wallet, error) {
		if fail {
			return nil, errors.New("cannot open it")
		}
		return wallet.New(m.w.Config, p, m.w.Home), nil
	}
	tryPassword(t, m, "main-pw")
	if m.unlocked == nil || m.session == nil {
		t.Fatal("not unlocked")
	}
	typeText(m, "N")
	view := m.View()
	fits80x24(t, "network", view)
	if v := flat(view); !strings.Contains(v, "> local") || !strings.Contains(v, "TESTNET") || !strings.Contains(v, "worth nothing") {
		t.Fatalf("view:\n%s", view)
	}
	// the network in use: nothing happens
	press(m, tea.KeyEnter)
	if m.screen != nil || m.next != nil || m.unlocked == nil {
		t.Fatal("choosing the same network changed something")
	}
	typeText(m, "N")
	press(m, tea.KeyDown)
	if press(m, tea.KeyEnter); m.next != nil || m.unlocked == nil || !strings.Contains(m.View(), "cannot open it") {
		t.Fatalf("a profile that does not open:\n%s", m.View())
	}
	fail = false
	m.working = 1
	if press(m, tea.KeyEnter); m.next != nil || m.unlocked == nil || !strings.Contains(m.View(), "still ending") {
		t.Fatalf("the network changed with work under way:\n%s", m.View())
	}
	m.Update(migratedMsg{epoch: m.epoch - 1}) // it ends, for a wallet locked since
	if m.working != 0 {
		t.Fatal("the work's end was not counted")
	}
	u, s := m.unlocked, m.session
	cmd := press(m, tea.KeyEnter)
	if cmd == nil || m.next == nil {
		t.Fatal("not chosen")
	}
	if _, quit := cmd().(tea.QuitMsg); !quit {
		t.Error("the program goes on with the first network's answers under way")
	}
	if !u.Locked() || m.unlocked != nil || m.session != nil || s == nil {
		t.Error("the wallet of the first network is still open")
	}
	n := m.onNext()
	if n.w.Store.Dir != filepath.Join(m.w.Home, "testnet", "accounts") || n.w.Profile.Network != config.Testnet {
		t.Fatalf("%s %+v", n.w.Store.Dir, n.w.Profile)
	}
	n.Update(n.loadAccounts()())
	view = n.View()
	fits80x24(t, "locked on testnet", view)
	if !strings.Contains(view, "TESTNET") || strings.Contains(view, addr["main"]) || len(n.accounts) != 0 || n.unlocked != nil {
		t.Fatalf("the new start:\n%s", view)
	}
}
