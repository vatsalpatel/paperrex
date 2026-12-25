package ui

import (
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/vatsalpatel/paperrex/internal/dash"
	"github.com/vatsalpatel/paperrex/internal/index"
)

// search is what / opens: tabs from the last scan, then conversations. The
// picker does the matching. Its own cursor and way of choosing aren't used.
type search struct {
	on     bool
	picker Picker
	// hit is the key of the selected line. Empty means the first one.
	hit string
	// asking is the picker's search number while an agent picks.
	asking int
	note   string
}

type askedMsg struct {
	search  int
	matches []index.Match
	note    string
	err     error
}

const conversationKey = "conversation:"

func (m Top) openSearch() (tea.Model, tea.Cmd) {
	p := m.search.picker
	p.Home, p.Load, p.Places, p.FullText = m.Home, m.Load, m.Places, m.FullText
	p.query = ""
	next, _ := p.requery()
	m.search = search{on: true, picker: next.(Picker)}
	return m, m.search.picker.Init()
}

func (m Top) closeSearch() Top {
	if l, ok := m.found(); ok && l.row != nil {
		m.selected = l.key
	}
	if m.search.picker.cancel != nil {
		m.search.picker.cancel()
	}
	m.search.on = false
	// Without a query, results that still arrive start nothing new.
	m.search.picker.query = ""
	m.search.picker.search++
	m.settle()
	return m
}

func (m Top) searchKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	page := max(m.space()-1, 1)
	switch msg.String() {
	case "ctrl+c":
		return m.closeSearch().quit()
	case "esc":
		return m.closeSearch(), nil
	case "up", "ctrl+p":
		m.moveHit(-1)
	case "down", "ctrl+n":
		m.moveHit(1)
	case "pgup":
		m.moveHit(-page)
	case "pgdown":
		m.moveHit(page)
	case "enter", "ctrl+t":
		return m.openHit()
	case "ctrl+a":
		return m.ask()
	default:
		return m.toPicker(msg)
	}
	return m, nil
}

// toPicker passes on text and results. A new query starts at the top again.
func (m Top) toPicker(msg tea.Msg) (tea.Model, tea.Cmd) {
	before := m.search.picker.query
	next, cmd := m.search.picker.Update(msg)
	m.search.picker = next.(Picker)
	if m.search.picker.query != before {
		m.search.hit, m.search.asking, m.search.note = "", 0, ""
	}
	return m, cmd
}

func (m Top) ask() (tea.Model, tea.Cmd) {
	question := strings.TrimSpace(m.search.picker.query)
	if question == "" || m.search.asking != 0 {
		return m, nil
	}
	id := m.search.picker.search
	m.search.asking, m.search.note = id, ""
	return m, func() tea.Msg {
		matches, note, err := m.Ask(question)
		return askedMsg{id, matches, note, err}
	}
}

func (m Top) asked(msg askedMsg) Top {
	if !m.search.on || msg.search != m.search.asking {
		return m
	}
	m.search.asking, m.search.note = 0, msg.note
	if msg.err != nil {
		m.search.note = msg.err.Error()
		return m
	}
	m.search.picker.pin(msg.matches)
	m.search.hit = ""
	if l := m.hits(); len(msg.matches) > 0 {
		if i := slices.IndexFunc(l, func(l line) bool { return l.entry != nil }); i >= 0 {
			m.search.hit = l[i].key
		}
	}
	return m
}

func (m Top) openHit() (tea.Model, tea.Cmd) {
	l, ok := m.found()
	if !ok {
		return m, nil
	}
	m = m.closeSearch()
	if m.busy[l.key] != "" {
		return m, nil
	}
	if l.row == nil {
		entry := *l.entry
		m.note = "opening " + entry.DisplayName(m.search.picker.placeOf(entry)) + "…"
		m.noteID++
		return m.start(l.key, "opening", func(string) (string, error) { return m.Open(entry) })
	}
	if l.row.Group != dash.Asleep {
		return m.start(l.key, "jumping", m.Jump)
	}
	return m.start(l.key, "waking", func(id string) (string, error) {
		if _, err := m.Wake(id); err != nil {
			return "", err
		}
		return m.Jump(id)
	})
}

// hits lists what matches, with titles in between.
func (m Top) hits() []line {
	var out []line
	shown := map[string]bool{}
	for _, r := range m.matching(m.search.picker.query) {
		if r.Group == dash.Other && !m.tree {
			continue
		}
		if len(out) == 0 {
			out = append(out, line{text: "TABS", style: bold})
		}
		shown[r.BlockID] = true
		out = append(out, line{key: r.BlockID, row: &r})
	}
	titled := false
	for _, r := range m.search.picker.rows {
		if at := m.search.picker.placeOf(r.entry).Pane; at != nil && shown[at.Pane.BlockID] && !m.search.picker.pinned {
			continue
		}
		if !titled {
			if len(out) > 0 {
				out = append(out, line{})
			}
			out, titled = append(out, line{text: "CONVERSATIONS", style: bold}), true
		}
		out = append(out, line{key: conversationKey + r.entry.ID, entry: &r.entry, inText: r.inText})
	}
	return out
}

func (m Top) found() (line, bool) {
	hits := m.hits()
	if i := m.hitAt(hits); i >= 0 {
		return hits[i], true
	}
	return line{}, false
}

// hitAt returns -1 when there is nothing to select.
func (m Top) hitAt(hits []line) int {
	if i := slices.IndexFunc(hits, func(l line) bool { return l.key != "" && l.key == m.search.hit }); i >= 0 {
		return i
	}
	return slices.IndexFunc(hits, func(l line) bool { return l.key != "" })
}

func (m *Top) moveHit(by int) {
	hits := m.hits()
	step := 1
	if by < 0 {
		step = -1
	}
	for i := m.hitAt(hits) + step; i >= 0 && i < len(hits) && by != 0; i += step {
		if hits[i].key != "" {
			m.search.hit = hits[i].key
			by -= step
		}
	}
}

func (m Top) searchFooter() string {
	p := m.search.picker
	switch {
	case m.search.asking != 0:
		return "asking Claude, this sends short summaries of up to 20 conversations…"
	case m.search.note != "":
		return oneLine(m.search.note, 200)
	case !p.loaded:
		return "reading conversations…"
	}
	parts := []string{strconv.Itoa(len(p.rows)) + " of " + strconv.Itoa(len(p.entries)) + " conversations"}
	if p.searching {
		parts = append(parts, "searching full text…")
	}
	if p.note != "" {
		parts = append(parts, oneLine(p.note, 200))
	}
	return strings.Join(parts, " · ")
}
