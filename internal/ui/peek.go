package ui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/vatsalpatel/paperrex/internal/dash"
	"github.com/vatsalpatel/paperrex/internal/human"
)

// peek shows an agent's whole last reply instead of the list.
type peek struct {
	block string
	where string
	text  string
	top   int
}

type peekMsg struct {
	peek
	err error
}

// losesMsg says what closing a pane would lose.
type losesMsg struct {
	doomed
	err error
}

// doomed is a pane that closes once the user agrees.
type doomed struct {
	block  string
	where  string
	losses []string
}

func (m Top) startPeek(r dash.Row) (tea.Model, tea.Cmd) {
	return m, func() tea.Msg {
		text, err := m.Peek(r.BlockID)
		return peekMsg{peek{block: r.BlockID, where: r.Where(), text: text}, err}
	}
}

func (m Top) peekKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	page := max(m.space()-1, 1)
	switch msg.String() {
	case "ctrl+c":
		return m.quit()
	case "esc", "p", "q":
		m.peek = peek{}
	case "up", "ctrl+p":
		m.peek.top--
	case "down", "ctrl+n":
		m.peek.top++
	case "pgup":
		m.peek.top -= page
	case "pgdown", "space":
		m.peek.top += page
	case "enter":
		block := m.peek.block
		m.peek = peek{}
		if m.busy[block] == "" {
			return m.start(block, "jumping", m.Jump)
		}
	}
	m.peek.top = max(min(m.peek.top, len(m.peekLines())-m.space()), 0)
	return m, nil
}

func (m Top) peekLines() []string {
	return strings.Split(ansi.Wrap(strings.TrimSpace(human.Printable(m.peek.text)), m.cols(), ""), "\n")
}

func (m Top) renderPeek() string {
	lines := m.peekLines()
	space := m.space()
	top := max(min(m.peek.top, len(lines)-space), 0)
	out := []string{bold.Render(clip(m.peek.where, m.cols())), ""}
	for _, l := range lines[top:min(top+space, len(lines))] {
		out = append(out, clip(l, m.cols()))
	}
	for len(out) < space+2 {
		out = append(out, "")
	}
	more := ""
	if top+space < len(lines) {
		more = "more below"
	}
	return strings.Join(append(out, more, faint.Render(clip("enter jump   ↑↓ scroll   esc back", m.cols()))), "\n")
}

func (m Top) checkClose(r dash.Row) (tea.Model, tea.Cmd) {
	m.busy = m.withBusy(r.BlockID, "checking")
	return m, func() tea.Msg {
		losses, err := m.Losses(r.BlockID)
		return losesMsg{doomed{r.BlockID, r.Where(), losses}, err}
	}
}

// closeKey answers the question. Closing looks again first, because the agent
// may have started something since.
func (m Top) closeKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	d := m.doomed
	m.doomed = doomed{}
	if msg.String() == "ctrl+c" {
		return m.quit()
	}
	if msg.String() != "y" {
		return m.say("kept " + d.where)
	}
	if m.busy[d.block] != "" {
		return m, nil
	}
	m.busy = m.withBusy(d.block, "closing")
	return m, func() tea.Msg {
		losses, err := m.Losses(d.block)
		if err != nil {
			return doneMsg{d.block, "", err}
		}
		if slices.ContainsFunc(losses, func(l string) bool { return !slices.Contains(d.losses, l) }) {
			return losesMsg{doomed{d.block, d.where, losses}, nil}
		}
		note, err := m.Close(d.block)
		return doneMsg{d.block, note, err}
	}
}

func (d doomed) question() string {
	text := "close " + d.where + "? "
	if len(d.losses) > 0 {
		text += "You'd lose: " + human.OneLine(strings.Join(d.losses, "; ")) + ". "
	} else {
		text += "Its conversation stays in the search. "
	}
	return text
}
