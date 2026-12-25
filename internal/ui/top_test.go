package ui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/vatsalpatel/paperrex/internal/dash"
	"github.com/vatsalpatel/paperrex/internal/proc"
)

func pane(tab string, group dash.Group) dash.Row {
	return dash.Row{BlockID: tab, Server: "local", Session: "hq", Tab: tab, Group: group, State: "s", Since: time.Now()}
}

func feed(m Top, msgs ...tea.Msg) (Top, tea.Cmd) {
	var cmd tea.Cmd
	for _, msg := range msgs {
		var next tea.Model
		next, cmd = m.Update(msg)
		m = next.(Top)
	}
	return m, cmd
}

var down = tea.KeyPressMsg{Code: tea.KeyDown}

func demoTop(calls *[]string) Top {
	action := func(name string) func(string) (string, error) {
		return func(id string) (string, error) {
			*calls = append(*calls, name+" "+id)
			return name, nil
		}
	}
	return Top{Jump: action("jump"), Wake: action("wake"), Nap: action("nap")}
}

func shot(rows ...dash.Row) scanMsg { return scanMsg{snap: dash.Snapshot{Rows: rows, Napping: true}} }

func TestTopCursorFollowsItsPane(t *testing.T) {
	m, _ := feed(demoTop(nil), shot(pane("a", dash.Working), pane("b", dash.Idle)), down)
	if m.selected != "b" {
		t.Fatalf("selected %q", m.selected)
	}
	m, _ = feed(m, shot(pane("b", dash.NeedsYou), pane("a", dash.Working)))
	if l, ok := m.current(); !ok || l.key != "b" {
		t.Errorf("on %q after b moved up", l.key)
	}
	m, _ = feed(m, shot(pane("a", dash.Working)))
	if m.selected != "a" {
		t.Errorf("selected %q after b closed", m.selected)
	}
	if _, cmd := feed(m, shot(), typed("n")); cmd != nil {
		t.Error("acted on an empty list")
	}
}

func TestTopActsOnceAndIgnoresOldScans(t *testing.T) {
	var calls []string
	m, _ := feed(demoTop(&calls), shot(pane("a", dash.Idle)))
	if _, cmd := feed(m, typed("w")); cmd == nil || len(calls) != 0 {
		t.Error("woke an awake tab")
	}
	m, cmd := feed(m, typed("n"))
	done := cmd()
	if _, again := feed(m, typed("n")); again != nil {
		t.Error("napped twice")
	}
	if leaving, quit := feed(m, typed("q")); quit != nil || !leaving.leaving {
		t.Error("quit in the middle of a nap")
	}
	m, _ = feed(m, done)
	if strings.Join(calls, ",") != "nap a" || len(m.busy) != 0 {
		t.Errorf("calls = %v, busy = %v", calls, m.busy)
	}
	m, _ = feed(m, shot(pane("old", dash.Idle)))
	if m.snap.Rows[0].Tab != "a" {
		t.Error("a scan from before the nap replaced the list")
	}
}

func TestTopTree(t *testing.T) {
	m, _ := feed(demoTop(nil), shot(pane("alpha", dash.Idle), pane("beta", dash.Asleep), pane("server", dash.Other)))
	if strings.Contains(m.Render(), "server") {
		t.Error("the list shows a pane without an agent")
	}
	tree, _ := feed(m, typed("t"))
	if !strings.Contains(tree.Render(), "server") || !strings.Contains(tree.Render(), "3 panes") {
		t.Error(tree.Render())
	}
	tree.selected = "server:local"
	tree.settle()
	if folded, _ := feed(tree, tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}); strings.Contains(folded.Render(), "alpha") {
		t.Error("folding a server left its tabs")
	}
}

func TestTopFitsAndShowsProcesses(t *testing.T) {
	before := proc.Parse([]byte("10 1 1024 0:01.00 claude\n11 10 2048 0:00.00 /opt/gopls serve\n"))
	now := proc.Parse([]byte("10 1 1024 0:02.00 claude\n11 10 2048 0:00.00 /opt/gopls serve\n"))
	before.At, now.At = time.Unix(100, 0), time.Unix(102, 0)
	busy := pane("wide 💤 "+strings.Repeat("n", 90), dash.NeedsYou)
	busy.PID, busy.Note = 10, "one\ntwo \x1b[31m "+strings.Repeat("long ", 5000)
	rows := []dash.Row{busy}
	for range 60 {
		rows = append(rows, pane("x"+strings.Repeat("y", len(rows)), dash.Idle))
	}
	m, _ := feed(demoTop(nil), tea.WindowSizeMsg{Width: 90, Height: 20}, shot(rows...),
		usageMsg{table: before}, usageMsg{table: now}, tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	out := m.Render()
	if !strings.Contains(out, "gopls serve") || !strings.Contains(out, "50%") || strings.Contains(out, "\x1b[31m") {
		t.Error(out)
	}
	for range 40 {
		m, _ = feed(m, down)
	}
	lines := strings.Split(m.Render(), "\n")
	if len(lines) != 20 {
		t.Errorf("%d lines on a 20 line screen", len(lines))
	}
	for _, l := range lines {
		if lipgloss.Width(l) > 90 {
			t.Errorf("%d wide: %s", lipgloss.Width(l), l)
		}
	}
}

func TestTopSlowsDownWithoutFocus(t *testing.T) {
	var scans, measures int
	m := Top{
		Scan:  func() (dash.Snapshot, error) { scans++; return dash.Snapshot{}, nil },
		Usage: func() (proc.Table, error) { measures++; return proc.Table{}, nil },
	}
	if m.every(scanEvery) != scanEvery {
		t.Error("slow from the start")
	}
	m, cmd := feed(m, tea.FocusMsg{})
	if cmd != nil {
		t.Error("refreshed twice for the focus it had all along")
	}
	m, _ = feed(m, tea.BlurMsg{})
	if m.every(scanEvery) != awayEvery || m.every(usageEvery) != awayEvery {
		t.Error("not slower without focus")
	}
	oldScan, oldUsage := m.scan, m.measured
	m, cmd = feed(m, tea.FocusMsg{})
	if m.every(usageEvery) != usageEvery {
		t.Error("still slow")
	}
	for _, c := range cmd().(tea.BatchMsg) {
		c()
	}
	if scans != 1 || measures != 1 {
		t.Errorf("coming back ran %d scans and %d measures", scans, measures)
	}
	// Timers from before must not start a second loop.
	for _, msg := range []tea.Msg{scanDue(oldScan), usageDue(oldUsage), usageMsg{id: oldUsage}, scanMsg{id: oldScan}} {
		if _, cmd := feed(m, msg); cmd != nil {
			t.Errorf("%T from before the visit still runs", msg)
		}
	}
	if _, cmd := feed(m, usageDue(m.measured)); cmd == nil {
		t.Error("the current timer does nothing")
	}
}
