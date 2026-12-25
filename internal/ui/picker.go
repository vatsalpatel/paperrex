package ui

import (
	"context"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/vatsalpatel/paperrex/internal/human"
	"github.com/vatsalpatel/paperrex/internal/index"
)

const searchDelay = 250 * time.Millisecond

var selected = lipgloss.NewStyle().Reverse(true)

type Pick int

const (
	Cancelled Pick = iota
	OpenHere
	OpenInTab
)

// Picker lists every conversation. The three functions run in the background.
type Picker struct {
	Home string
	// Why holds reasons by conversation ID, shown instead of the last reply.
	Why  map[string]string
	Load func() []index.Entry
	// Places also returns a note when it couldn't see every tab.
	Places   func() (map[string]index.Place, string)
	FullText func(context.Context, []index.Entry, map[string]index.Place, []string) map[string]bool

	Pick   Pick
	Chosen index.Entry
	Place  index.Place

	entries []index.Entry
	loaded  bool
	places  map[string]index.Place
	placed  bool
	note    string
	// waiting holds a pick made before the open tabs were known, because it
	// could open a second copy of a running conversation.
	waiting Pick

	query     string
	search    int
	searching bool
	cancel    context.CancelFunc
	inText    map[string]bool

	rows []row
	// pinned rows came from an agent and stay until the query changes.
	pinned bool
	cursor int
	width  int
	height int
}

type row struct {
	entry  index.Entry
	inText bool
}

type entriesMsg []index.Entry

type placesMsg struct {
	places map[string]index.Place
	note   string
}

type searchMsg int

type foundMsg struct {
	search int
	ids    map[string]bool
}

func (m Picker) Init() tea.Cmd {
	return tea.Batch(
		func() tea.Msg { return entriesMsg(m.Load()) },
		func() tea.Msg {
			places, note := m.Places()
			return placesMsg{places, note}
		},
	)
}

func (m Picker) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case entriesMsg:
		m.entries, m.loaded = msg, true
		return m.requery()
	case placesMsg:
		m.places, m.note, m.placed = msg.places, msg.note, true
		m.filter()
		if m.waiting != Cancelled {
			return m.choose(m.waiting)
		}
	case searchMsg:
		if int(msg) != m.search {
			return m, nil
		}
		ctx, cancel := context.WithCancel(context.Background())
		m.cancel, m.searching = cancel, true
		entries, places, terms, id := m.entries, m.places, index.Terms(m.query), m.search
		return m, func() tea.Msg { return foundMsg{id, m.FullText(ctx, entries, places, terms)} }
	case foundMsg:
		if msg.search == m.search {
			m.inText, m.searching = msg.ids, false
			m.filter()
		}
	case tea.PasteMsg:
		m.query += human.OneLine(msg.Content)
		return m.requery()
	case tea.KeyPressMsg:
		return m.key(msg)
	}
	return m, nil
}

func (m Picker) key(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	page := max(m.listHeight()-1, 1)
	switch msg.String() {
	case "esc", "ctrl+c":
		if m.cancel != nil {
			m.cancel()
		}
		return m, tea.Quit
	case "enter":
		return m.choose(OpenHere)
	case "ctrl+t":
		return m.choose(OpenInTab)
	case "up", "ctrl+p":
		m.move(-1)
	case "down", "ctrl+n":
		m.move(1)
	case "pgup":
		m.move(-page)
	case "pgdown":
		m.move(page)
	case "backspace":
		if r := []rune(m.query); len(r) > 0 {
			m.query = string(r[:len(r)-1])
			return m.requery()
		}
	case "ctrl+u":
		m.query = ""
		return m.requery()
	case "ctrl+w":
		q := strings.TrimRight(m.query, " ")
		m.query = q[:strings.LastIndex(q, " ")+1]
		return m.requery()
	default:
		if msg.Text != "" {
			m.query += msg.Text
			return m.requery()
		}
	}
	return m, nil
}

func (m *Picker) move(by int) {
	m.waiting = Cancelled
	m.cursor = max(min(m.cursor+by, len(m.rows)-1), 0)
}

func (m Picker) choose(p Pick) (tea.Model, tea.Cmd) {
	if len(m.rows) == 0 {
		return m, nil
	}
	if !m.placed {
		m.waiting = p
		return m, nil
	}
	if m.cancel != nil {
		m.cancel()
	}
	m.Pick, m.Chosen = p, m.rows[m.cursor].entry
	m.Place = m.placeOf(m.Chosen)
	return m, tea.Quit
}

// requery filters right away, and searches full text once typing pauses.
func (m Picker) requery() (tea.Model, tea.Cmd) {
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	m.search++
	m.inText, m.searching = nil, false
	if m.pinned {
		m.pinned, m.Why = false, nil
	}
	m.waiting = Cancelled
	m.cursor = 0
	m.filter()
	if !m.loaded || len(index.Terms(m.query)) == 0 {
		return m, nil
	}
	id := m.search
	return m, tea.Tick(searchDelay, func(time.Time) tea.Msg { return searchMsg(id) })
}

// filter keeps the cursor on the same conversation when results arrive.
func (m *Picker) filter() {
	if m.pinned {
		return
	}
	current := ""
	if m.cursor < len(m.rows) {
		current = m.rows[m.cursor].entry.ID
	}
	terms := index.Terms(m.query)
	var rows, inText []row
	for _, e := range m.entries {
		switch {
		case len(e.Missing(m.placeOf(e), terms)) == 0:
			rows = append(rows, row{entry: e})
		case m.inText[e.ID]:
			inText = append(inText, row{entry: e, inText: true})
		}
	}
	atTop := m.cursor == 0
	m.rows = append(rows, inText...)
	m.cursor = 0
	for i, r := range m.rows {
		if !atTop && r.entry.ID == current {
			m.cursor = i
		}
	}
}

func (m *Picker) pin(matches []index.Match) {
	m.rows, m.pinned, m.Why = nil, true, map[string]string{}
	for _, match := range matches {
		m.rows = append(m.rows, row{entry: match.Entry})
		m.Why[match.ID] = match.Why
	}
}

func (m Picker) placeOf(e index.Entry) index.Place { return m.places[strings.ToLower(e.ID)] }

func (m Picker) listHeight() int {
	if m.height == 0 {
		return 20
	}
	return max(m.height-4, 1)
}

func (m Picker) View() tea.View {
	v := tea.NewView(m.Render())
	v.AltScreen = true
	return v
}

func (m Picker) Render() string {
	width := m.width
	if width <= 0 {
		width = 100
	}
	lines := []string{clip("> "+human.OneLine(m.query)+"▏", width), ""}
	height := m.listHeight()
	start := max(min(m.cursor-height/2, len(m.rows)-height), 0)
	for i := start; i < min(start+height, len(m.rows)); i++ {
		text := m.line(m.rows[i], width)
		if i == m.cursor {
			text = selected.Render(text)
		}
		lines = append(lines, text)
	}
	for len(lines) < height+2 {
		lines = append(lines, "")
	}
	return strings.Join(append(lines, faint.Render(clip(m.status(), width)),
		faint.Render(clip("enter resume here or jump   ⌃T new tab   esc close", width))), "\n")
}

func (m Picker) status() string {
	if !m.loaded {
		return "reading conversations…"
	}
	parts := []string{strconv.Itoa(len(m.rows)) + " of " + strconv.Itoa(len(m.entries))}
	switch {
	case m.waiting != Cancelled:
		parts = append(parts, "checking whether it's open…")
	case !m.placed:
		parts = append(parts, "looking for open tabs…")
	}
	if m.searching {
		parts = append(parts, "searching full text…")
	}
	if m.note != "" {
		parts = append(parts, human.OneLine(m.note))
	}
	return strings.Join(parts, " · ")
}

func (m Picker) line(r row, width int) string {
	place := m.placeOf(r.entry)
	where := ""
	switch place.Kind {
	case index.Open:
		where = "● open"
	case index.Asleep:
		where = "z asleep"
	case index.Closed:
		where = "closed tab"
	}
	reply := oneLine(r.entry.LastReply, width)
	if why := m.Why[r.entry.ID]; why != "" {
		reply = oneLine(why, width)
	}
	if r.inText {
		reply = "[in text] " + reply
	}
	name := cell(oneLine(r.entry.DisplayName(place), width), max(width/4, 12))
	folder := cell(human.OneLine(human.Path(r.entry.CWD, m.Home)), max(width/5, 10))
	age := cell(human.Age(time.Since(r.entry.UpdatedAt)), 5)
	return cell("  "+name+"  "+folder+"  "+age+"  "+cell(where, 10)+"  "+reply, width)
}

// oneLine looks only at the start of a text, because replies and first prompts
// can be very long and every frame draws them again.
func oneLine(s string, width int) string {
	limit := 8 * width
	if len(s) > limit {
		s = strings.ToValidUTF8(s[:limit], "")
	}
	return human.OneLine(s)
}

// cell pads or cuts text to an exact width.
func cell(s string, width int) string {
	s = clip(s, width)
	return s + strings.Repeat(" ", max(width-lipgloss.Width(s), 0))
}

func (m Picker) Run() (Picker, error) {
	final, err := tea.NewProgram(m).Run()
	if err != nil {
		return Picker{}, err
	}
	return final.(Picker), nil
}
