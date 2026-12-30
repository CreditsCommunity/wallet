package tui

import (
	"errors"
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/CreditsCommunity/wallet/internal/config"
)

// networkScreen chooses the node profile, and with it the network (spec 5.1). The choice lasts
// until the wallet is closed: it always starts on the configuration's profile.
type networkScreen struct {
	rows []config.Profile
	sel  int
	err  error
}

func (m *model) chooseNetwork() {
	if m.openProfile == nil {
		return
	}
	s := &networkScreen{rows: m.w.Config.Choices()}
	for i, p := range s.rows {
		if p.Name == m.w.Profile.Name {
			s.sel = i
		}
	}
	m.screen = s
}

func (*networkScreen) title() string { return "Network" }

func (s *networkScreen) update(m *model, msg tea.Msg) tea.Cmd {
	k, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}
	switch k.String() {
	case "esc", "q":
		return m.back()
	case "up", "k":
		s.sel = max(s.sel-1, 0)
	case "down", "j":
		s.sel = min(s.sel+1, len(s.rows)-1)
	case "enter":
		p := s.rows[s.sel]
		if p.Name == m.w.Profile.Name {
			return m.back()
		}
		if m.working > 0 { // its end, dropped with the program, would leave keys in memory
			s.err = errors.New("work started before is still ending: try again in a moment")
			return nil
		}
		w, err := m.openProfile(p)
		if err != nil {
			s.err = err
			return nil
		}
		w.KDF = m.w.KDF
		m.lockSession("", "")
		m.next = w
		return tea.Quit
	}
	return nil
}

func (s *networkScreen) view(m *model) string {
	var b strings.Builder
	rows := max(m.height-12, 3)
	first := max(0, s.sel-rows+1)
	for i := first; i < len(s.rows) && i < first+rows; i++ {
		p := s.rows[i]
		badge := stTestnet.Render(p.Network.Label())
		if p.Network.IsMainnet() {
			badge = stMainnet.Render(p.Network.Label())
		}
		here := ""
		if p.Name == m.w.Profile.Name {
			here = stDim.Render("  now")
		}
		name := fmt.Sprintf("%-18s", truncate(printable(p.Name), 18))
		if i == s.sel {
			name = stSel.Render("> " + name)
		} else {
			name = "  " + name
		}
		b.WriteString(truncate(name+" "+badge+" "+printable(p.Address)+here, m.width-1) + "\n")
	}
	b.WriteString("\n" + ansi.Wordwrap("Test networks have accounts and a wallet password of their own: a transaction signed there could be repeated on mainnet with the same key. CS on a test network are worth nothing. The wallet locks when you change network, and starts on the usual one next time.", max(m.width-2, 20), "") + "\n")
	if s.err != nil {
		b.WriteString("\n" + stBad.Render(ansi.Wordwrap(oneLine(s.err.Error()), max(m.width-2, 20), "")) + "\n")
	}
	b.WriteString("\n" + keyHelp("Enter", "use it", "Esc", "back"))
	return b.String()
}

// onNext is the interface on the network chosen: a new model, locked, that keeps only the size of
// the terminal and what is said once.
func (m *model) onNext() *model {
	n := newModel(m.next)
	n.width, n.height, n.now, n.memWarned = m.width, m.height, m.now, m.memWarned
	n.lock.note = "now on " + n.w.Profile.Network.Label()
	return n
}
