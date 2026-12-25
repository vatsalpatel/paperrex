package ui

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/vatsalpatel/paperrex/internal/dash"
	"github.com/vatsalpatel/paperrex/internal/human"
	"github.com/vatsalpatel/paperrex/internal/index"
	"github.com/vatsalpatel/paperrex/internal/proc"
)

const (
	scanEvery  = 5 * time.Second
	usageEvery = 2 * time.Second
	noteFor    = 8 * time.Second
	// awayEvery replaces both while the pane has no focus. It still refreshes,
	// because a pane next to the focused one is in view too.
	awayEvery = 30 * time.Second
)

var (
	bold   = lipgloss.NewStyle().Bold(true)
	urgent = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Yellow)
	marks  = map[dash.Group]string{dash.NeedsYou: "■", dash.Working: "●", dash.Idle: "○", dash.Asleep: "z", dash.Other: "·"}
	titles = map[dash.Group]string{
		dash.NeedsYou: "NEEDS YOU", dash.Working: "WORKING", dash.Idle: "IDLE", dash.Asleep: "ASLEEP",
	}
)

// Top is the dashboard. Its functions run in the background, and the actions
// return a line to show.
type Top struct {
	Scan  func() (dash.Snapshot, error)
	Usage func() (proc.Table, error)
	Jump  func(blockID string) (string, error)
	Wake  func(blockID string) (string, error)
	Nap   func(blockID string) (string, error)
	Pin   func(blockID string, on bool) (string, error)

	// Peek returns the agent's whole last reply.
	Peek func(blockID string) (string, error)
	// Losses says what closing the pane would lose.
	Losses func(blockID string) ([]string, error)
	Close  func(blockID string) (string, error)

	// For the search.
	Home     string
	Load     func() []index.Entry
	Places   func() (map[string]index.Place, string)
	FullText func(context.Context, []index.Entry, map[string]index.Place, []string) map[string]bool
	Ask      func(question string) ([]index.Match, string, error)
	// Open resumes a conversation in a new tab, or jumps to the one it has.
	Open func(index.Entry) (string, error)

	snap    dash.Snapshot
	scanned bool
	// scan numbers scans, so a result from before an action doesn't undo it.
	scan  int
	usage proc.Usage
	// measured numbers the usage timers, so that only the newest one counts.
	measured int
	away     bool

	tree     bool
	open     map[string]bool
	closed   map[string]bool
	selected string
	cursor   int

	search search
	peek   peek
	doomed doomed

	busy   map[string]string
	note   string
	noteID int
	// leaving waits for running actions, because half a nap would leave a pane
	// without its agent.
	leaving bool

	width  int
	height int
}

type scanMsg struct {
	id   int
	snap dash.Snapshot
	err  error
}

type scanDue int

type usageMsg struct {
	id    int
	table proc.Table
	err   error
}

type usageDue int

type doneMsg struct {
	block string
	note  string
	err   error
}

type noteOver int

func (m Top) Init() tea.Cmd { return tea.Batch(m.rescan(), m.measure()) }

func (m Top) rescan() tea.Cmd {
	id := m.scan
	return func() tea.Msg {
		snap, err := m.Scan()
		return scanMsg{id, snap, err}
	}
}

func (m Top) measure() tea.Cmd {
	id := m.measured
	return func() tea.Msg {
		table, err := m.Usage()
		return usageMsg{id, table, err}
	}
}

func (m Top) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case scanMsg:
		if msg.id != m.scan {
			return m, nil
		}
		var cmd tea.Cmd
		if msg.err != nil {
			m, cmd = m.say("can't read Rex: " + msg.err.Error())
		} else {
			m.snap, m.scanned = msg.snap, true
			m.settle()
		}
		id := m.scan
		return m, tea.Batch(cmd, tea.Tick(m.every(scanEvery), func(time.Time) tea.Msg { return scanDue(id) }))
	case scanDue:
		if int(msg) == m.scan {
			return m, m.rescan()
		}
	case usageMsg:
		if msg.id != m.measured {
			return m, nil
		}
		if msg.err == nil {
			m.usage = proc.Usage{Before: m.usage.Now, Now: msg.table}
			m.settle()
		}
		id := m.measured
		return m, tea.Tick(m.every(usageEvery), func(time.Time) tea.Msg { return usageDue(id) })
	case usageDue:
		if int(msg) == m.measured {
			return m, m.measure()
		}
	case tea.BlurMsg:
		m.away = true
	case tea.FocusMsg:
		if m.away {
			m.away = false
			m.scan++
			m.measured++
			return m, tea.Batch(m.rescan(), m.measure())
		}
	case doneMsg:
		m.busy = maps.Clone(m.busy)
		delete(m.busy, msg.block)
		if m.leaving && len(m.busy) == 0 {
			return m, tea.Quit
		}
		text := msg.note
		if msg.err != nil {
			text = msg.err.Error()
		}
		m, cmd := m.say(text)
		m.scan++
		return m, tea.Batch(cmd, m.rescan())
	case noteOver:
		if int(msg) == m.noteID {
			m.note = ""
		}
	case tea.PasteMsg:
		if m.search.on {
			return m.toPicker(msg)
		}
	case entriesMsg, placesMsg, searchMsg, foundMsg:
		return m.toPicker(msg)
	case peekMsg:
		if msg.err != nil {
			return m.say(msg.err.Error())
		}
		if !m.search.on && m.doomed.block == "" && m.selected == msg.block {
			m.peek = msg.peek
		}
	case losesMsg:
		m.busy = maps.Clone(m.busy)
		delete(m.busy, msg.block)
		if m.leaving {
			if len(m.busy) == 0 {
				return m, tea.Quit
			}
			return m, nil
		}
		if msg.err != nil {
			return m.say(msg.err.Error())
		}
		m.doomed = msg.doomed
	case askedMsg:
		return m.asked(msg), nil
	case tea.KeyPressMsg:
		switch {
		case m.doomed.block != "":
			return m.closeKey(msg)
		case m.search.on:
			return m.searchKey(msg)
		case m.peek.block != "":
			return m.peekKey(msg)
		}
		return m.key(msg)
	}
	return m, nil
}

func (m Top) every(usual time.Duration) time.Duration {
	if m.away {
		return awayEvery
	}
	return usual
}

func (m Top) quit() (tea.Model, tea.Cmd) {
	if len(m.busy) == 0 {
		return m, tea.Quit
	}
	m.leaving = true
	return m, nil
}

func (m Top) say(text string) (Top, tea.Cmd) {
	m.note = human.OneLine(text)
	m.noteID++
	id := m.noteID
	return m, tea.Tick(noteFor, func(time.Time) tea.Msg { return noteOver(id) })
}

func (m Top) key(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "ctrl+c":
		return m.quit()
	case "up", "ctrl+p":
		m.move(-1)
	case "down", "ctrl+n":
		m.move(1)
	case "pgup":
		m.move(-10)
	case "pgdown":
		m.move(10)
	case "t":
		m.tree = !m.tree
	case "/":
		return m.openSearch()
	case "space":
		m.toggle()
	case "enter", "w", "n", "k", "p", "x":
		return m.act(msg.String())
	}
	m.settle()
	return m, nil
}

func (m Top) act(key string) (tea.Model, tea.Cmd) {
	l, ok := m.current()
	if !ok {
		return m, nil
	}
	if l.row == nil {
		if key == "enter" {
			m.toggle()
			m.settle()
		}
		return m, nil
	}
	row := *l.row
	if m.busy[row.BlockID] != "" {
		return m, nil
	}
	run := func(doing string, action func(string) (string, error)) (tea.Model, tea.Cmd) {
		return m.start(row.BlockID, doing, action)
	}
	agent := row.Group != dash.Other
	switch {
	case key == "enter":
		return run("jumping", m.Jump)
	case !agent:
		return m.say(row.Where() + " has no agent in it")
	case key == "p":
		return m.startPeek(row)
	case key == "x":
		return m.checkClose(row)
	case key == "k":
		return run("saving", func(id string) (string, error) { return m.Pin(id, !row.Pinned) })
	case key == "w" && row.Group != dash.Asleep:
		return m.say(row.Where() + " is awake")
	case key == "w":
		return run("waking", m.Wake)
	case row.Group == dash.Asleep:
		return m.say(row.Where() + " is asleep already")
	}
	return run("napping", m.Nap)
}

func (m Top) start(key, doing string, action func(string) (string, error)) (tea.Model, tea.Cmd) {
	m.busy = m.withBusy(key, doing)
	return m, func() tea.Msg {
		note, err := action(key)
		return doneMsg{key, note, err}
	}
}

func (m Top) withBusy(key, doing string) map[string]string {
	busy := maps.Clone(m.busy)
	if busy == nil {
		busy = map[string]string{}
	}
	busy[key] = doing
	return busy
}

func (m *Top) toggle() {
	l, ok := m.current()
	if !ok {
		return
	}
	flip := func(set map[string]bool) map[string]bool {
		set = maps.Clone(set)
		if set == nil {
			set = map[string]bool{}
		}
		set[l.key] = !set[l.key]
		return set
	}
	if l.row == nil {
		m.closed = flip(m.closed)
	} else {
		m.open = flip(m.open)
	}
}

// line is one line of the list. Lines without a key can't be selected.
type line struct {
	key string
	row *dash.Row
	// entry and inText belong to search results.
	entry  *index.Entry
	inText bool
	text   string
	// style colors titles and process lines.
	style lipgloss.Style
	depth int
}

func (m Top) matching(query string) []dash.Row {
	var rows []dash.Row
	terms := index.Terms(query)
	for _, r := range m.snap.Rows {
		text := strings.ToLower(strings.Join([]string{r.Where(), r.State, r.Program, r.Note, r.Held}, " "))
		if !slices.ContainsFunc(terms, func(t string) bool { return !strings.Contains(text, t) }) {
			rows = append(rows, r)
		}
	}
	return rows
}

func (m Top) lines() []line {
	rows := m.snap.Rows
	if m.tree {
		return m.treeLines(slices.Clone(rows))
	}
	var out []line
	group := dash.Group(-1)
	for _, r := range rows {
		if r.Group == dash.Other {
			continue
		}
		if r.Group != group {
			if group >= 0 {
				out = append(out, line{})
			}
			group = r.Group
			style := bold
			if group == dash.NeedsYou {
				style = urgent
			}
			out = append(out, line{text: titles[group], style: style})
		}
		out = append(out, line{key: r.BlockID, row: &r})
		out = append(out, m.processes(r, 2)...)
	}
	return out
}

func (m Top) treeLines(rows []dash.Row) []line {
	slices.SortStableFunc(rows, func(a, b dash.Row) int {
		return slices.Compare([]string{a.Server, a.Session, a.Tab}, []string{b.Server, b.Session, b.Tab})
	})
	var out []line
	heading := func(key, name string, depth int, inside func(dash.Row) bool) bool {
		fold := "▼ "
		if m.closed[key] {
			fold = "▶ "
		}
		out = append(out, line{key: key, depth: depth, style: bold, text: fold + human.OneLine(name) + "  " + summary(rows, inside)})
		return !m.closed[key]
	}
	server, session := "", ""
	serverOpen, sessionOpen := false, false
	for _, r := range rows {
		if key := "server:" + r.Server; key != server {
			server, session = key, ""
			serverOpen = heading(key, r.Server, 0, func(o dash.Row) bool { return o.Server == r.Server })
		}
		if !serverOpen {
			continue
		}
		if key := server + "/" + r.Session; key != session {
			session = key
			sessionOpen = heading(key, r.Session, 1, func(o dash.Row) bool { return o.Server == r.Server && o.Session == r.Session })
		}
		if !sessionOpen {
			continue
		}
		out = append(out, line{key: r.BlockID, row: &r, depth: 2})
		out = append(out, m.processes(r, 4)...)
	}
	return out
}

func summary(rows []dash.Row, inside func(dash.Row) bool) string {
	total := 0
	count := map[dash.Group]int{}
	for _, r := range rows {
		if inside(r) {
			total++
			count[r.Group]++
		}
	}
	parts := []string{strconv.Itoa(total) + " panes"}
	if total == 1 {
		parts[0] = "1 pane"
	}
	for _, g := range []dash.Group{dash.NeedsYou, dash.Working, dash.Asleep} {
		if count[g] > 0 {
			parts = append(parts, strconv.Itoa(count[g])+" "+strings.ToLower(titles[g]))
		}
	}
	return strings.Join(parts, " · ")
}

func (m Top) processes(r dash.Row, depth int) []line {
	if !m.open[r.BlockID] {
		return nil
	}
	var out []line
	var walk func(pid, depth int)
	walk = func(pid, depth int) {
		p, ok := m.usage.Now.Get(pid)
		if !ok {
			return
		}
		words := strings.Fields(p.Command)
		name := strconv.Itoa(pid)
		if len(words) > 0 {
			words[0] = words[0][strings.LastIndex(words[0], "/")+1:]
			name = strings.Join(words, " ")
		}
		out = append(out, line{
			depth: depth, style: faint,
			text: "└ " + human.OneLine(name) + "\x00" + percent(m.usage.CPU(pid)) + "\x00" + human.Bytes(p.Memory),
		})
		for _, c := range m.usage.Now.Children(pid) {
			walk(c.PID, depth+1)
		}
	}
	walk(r.PID, depth)
	return out
}

func (m Top) current() (line, bool) {
	lines := m.lines()
	if m.cursor < len(lines) && lines[m.cursor].key != "" {
		return lines[m.cursor], true
	}
	return line{}, false
}

// settle puts the cursor back on the pane it was on, because rows move when
// states change. If the pane is gone, it goes to the nearest row.
func (m *Top) settle() {
	lines := m.lines()
	if i := slices.IndexFunc(lines, func(l line) bool { return l.key != "" && l.key == m.selected }); i >= 0 {
		m.cursor = i
		return
	}
	m.selected = ""
	best := -1
	for i, l := range lines {
		if l.key != "" && (best < 0 || distance(i, m.cursor) < distance(best, m.cursor)) {
			best = i
		}
	}
	m.cursor = max(best, 0)
	if best >= 0 {
		m.selected = lines[best].key
	}
}

func distance(a, b int) int { return max(a-b, b-a) }

func (m *Top) move(by int) {
	lines := m.lines()
	step := 1
	if by < 0 {
		step = -1
	}
	for i := m.cursor + step; i >= 0 && i < len(lines) && by != 0; i += step {
		if lines[i].key != "" {
			m.cursor, m.selected = i, lines[i].key
			by -= step
		}
	}
}

func (m Top) View() tea.View {
	v := tea.NewView(m.Render())
	v.AltScreen = true
	v.ReportFocus = true
	return v
}

func (m Top) Render() string {
	if m.peek.block != "" && m.doomed.block == "" {
		return m.renderPeek()
	}
	width := m.cols()
	lines, cursor := m.lines(), m.cursor
	second, footer := "", m.footer()
	help := "enter jump   p peek   w wake   n nap   k keep awake   x close   / search   space processes   t " + m.otherView() + "   q quit"
	if m.search.on {
		lines = m.hits()
		cursor = m.hitAt(lines)
		second, footer = "/ "+human.OneLine(m.search.picker.query)+"▏", m.searchFooter()
		help = "enter open   ↑↓ select   ⌃A ask Claude   esc back"
	}
	if m.doomed.block != "" {
		footer, help = m.doomed.question(), "y close   any other key keeps it"
	}
	out := []string{bold.Render(clip(m.header(), width)), clip(second, width)}
	space := m.space()
	start := max(min(cursor-space/2, len(lines)-space), 0)
	for i := start; i < min(start+space, len(lines)); i++ {
		text := m.draw(lines[i], width)
		if i == cursor && lines[i].key != "" {
			text = selected.Render(text)
		} else {
			text = lines[i].style.Render(text)
		}
		out = append(out, text)
	}
	for len(out) < space+2 {
		out = append(out, "")
	}
	return strings.Join(append(out, clip(footer, width), faint.Render(clip(help, width))), "\n")
}

func (m Top) cols() int {
	if m.width <= 0 {
		return 120
	}
	return m.width
}

// space is how many list lines fit.
func (m Top) space() int {
	if m.height <= 0 {
		return 36
	}
	return max(m.height-4, 1)
}

func (m Top) otherView() string {
	if m.tree {
		return "list"
	}
	return "tree"
}

func (m Top) header() string {
	if !m.scanned {
		return "prx top · reading tabs…"
	}
	agents, asleep, blocked, finished := 0, 0, 0, 0
	cpu, memory := 0.0, int64(0)
	for _, r := range m.snap.Rows {
		cpu += m.usage.TreeCPU(r.PID)
		memory += m.usage.Now.TreeMemory(r.PID)
		switch {
		case r.Group == dash.Asleep:
			asleep++
		case r.Group != dash.Other:
			agents++
		}
		switch r.State {
		case "blocked":
			blocked++
		case "finished":
			finished++
		}
	}
	parts := []string{
		"prx top", strconv.Itoa(agents) + " awake", strconv.Itoa(asleep) + " asleep",
		strconv.Itoa(blocked) + " blocked", strconv.Itoa(finished) + " finished",
		"CPU " + strings.TrimSpace(percent(cpu)), human.Bytes(memory),
	}
	if m.snap.Swap > 0 {
		parts = append(parts, "swap "+human.GB(m.snap.Swap))
	}
	if m.snap.Freed > 0 {
		parts = append(parts, "naps freed "+human.GB(m.snap.Freed)+" this week")
	}
	return strings.Join(parts, " · ")
}

func (m Top) footer() string {
	switch {
	case m.leaving:
		return "finishing first, then closing…"
	case m.note != "":
		return m.note
	case len(m.snap.Warnings) > 0:
		return "warning: " + human.OneLine(strings.Join(m.snap.Warnings, "; "))
	case m.scanned && !m.snap.Napping:
		return "prx daemon isn't running, so nothing naps by itself"
	}
	return ""
}

func (m Top) draw(l line, width int) string {
	indent := strings.Repeat("  ", l.depth)
	const cpuWidth, memoryWidth = 6, 9
	usage := func(cpu, memory string) string {
		return fmt.Sprint("  ", right(cpu, cpuWidth), right(memory, memoryWidth))
	}
	left := max(width-cpuWidth-memoryWidth-2, 10)
	if l.entry != nil {
		return m.search.picker.line(row{entry: *l.entry, inText: l.inText}, width)
	}
	if l.row == nil {
		text, numbers, ok := strings.Cut(l.text, "\x00")
		if !ok {
			return clip(indent+l.text, width)
		}
		cpu, memory, _ := strings.Cut(numbers, "\x00")
		return clip(cell(indent+text, left)+usage(cpu, memory), width)
	}

	r := *l.row
	name := r.Where()
	if m.tree && !m.search.on {
		name = human.OneLine(r.Tab)
	}
	state := r.State
	if doing := m.busy[r.BlockID]; doing != "" {
		state = doing + "…"
	}
	age := ""
	if !r.Since.IsZero() {
		age = human.Age(time.Since(r.Since))
	}
	if r.Group == dash.Other {
		state, age = human.OneLine(r.Program), ""
	}
	text := indent + marks[r.Group] + " " + cell(name, max(left/3-2*l.depth, 12)) + "  " + cell(state, 11) + "  " + right(age, 4) + "  " + m.detail(r, width)
	cpu, memory := percent(m.usage.TreeCPU(r.PID)), human.Bytes(m.usage.Now.TreeMemory(r.PID))
	if r.PID == 0 {
		cpu, memory = "", ""
	}
	return clip(cell(text, left)+usage(cpu, memory), width)
}

func (m Top) detail(r dash.Row, width int) string {
	var parts []string
	if r.Pinned {
		parts = append(parts, "kept awake")
	}
	switch {
	case r.Group == dash.Asleep:
		parts = append(parts, "freed "+human.Bytes(r.Freed))
	case r.Group == dash.NeedsYou && r.Note != "":
		return strings.Join(append(parts, oneLine(r.Note, width)), " · ")
	case r.Pinned:
	case r.Held != "":
		parts = append(parts, "won't nap: "+r.Held)
	case !r.NapAt.IsZero():
		if left := time.Until(r.NapAt); left > 0 {
			parts = append(parts, "naps in "+human.Duration(left))
		} else {
			parts = append(parts, "naps at the next check")
		}
	}
	return strings.Join(parts, " · ")
}

func percent(share float64) string { return strconv.Itoa(int(share*100+0.5)) + "%" }

func right(s string, width int) string {
	return strings.Repeat(" ", max(width-lipgloss.Width(s), 0)) + s
}

func (m Top) Run() error {
	_, err := tea.NewProgram(m).Run()
	return err
}
