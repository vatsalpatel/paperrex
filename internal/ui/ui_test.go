package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/vatsalpatel/paperrex/internal/agent"
	"github.com/vatsalpatel/paperrex/internal/index"
)

func entry(id, name, reply string) index.Entry {
	return index.Entry{Conversation: agent.Conversation{ID: id, Name: name, LastReply: reply, UpdatedAt: time.Now()}}
}

func step(t *testing.T, m Picker, msgs ...tea.Msg) (Picker, tea.Cmd) {
	t.Helper()
	var cmd tea.Cmd
	for _, msg := range msgs {
		var next tea.Model
		next, cmd = m.Update(msg)
		m = next.(Picker)
	}
	return m, cmd
}

func typed(s string) tea.Msg { return tea.KeyPressMsg{Text: s, Code: []rune(s)[0]} }

var enter = tea.KeyPressMsg{Code: tea.KeyEnter}

func demoPicker() Picker {
	return Picker{FullText: func(context.Context, []index.Entry, map[string]index.Place, []string) map[string]bool {
		return map[string]bool{"C": true}
	}}
}

var demo = entriesMsg{entry("A", "website", "shipped"), entry("B", "infra", "PR is ready"), entry("C", "notes", "ok")}

func TestPickerFiltersNamesRepliesAndTabs(t *testing.T) {
	places := placesMsg{places: map[string]index.Place{"b": {Kind: index.Closed, Tab: "infra", Labels: []string{"old label", "infra"}}}}
	for query, want := range map[string]string{"WEB": "A", "ready pr": "B", "old": "B", "zzz": ""} {
		m, _ := step(t, demoPicker(), demo, places)
		for _, r := range query {
			m, _ = step(t, m, typed(string(r)))
		}
		got := ""
		for _, r := range m.rows {
			got += r.entry.ID
		}
		if got != want {
			t.Errorf("%q found %q, want %q", query, got, want)
		}
	}
}

func TestPickerAddsFullTextMatches(t *testing.T) {
	m, _ := step(t, demoPicker(), demo, placesMsg{}, typed("w"))
	stale := searchMsg(m.search)
	m, _ = step(t, m, typed("e"))
	if _, cmd := step(t, m, stale); cmd != nil {
		t.Error("searched for an outdated query")
	}
	m, cmd := step(t, m, searchMsg(m.search))
	m, _ = step(t, m, cmd())
	if len(m.rows) != 2 || m.rows[0].entry.ID != "A" || m.rows[1].entry.ID != "C" || !m.rows[1].inText {
		t.Errorf("rows = %+v", m.rows)
	}
}

func TestPickerWaitsForPlacesBeforeOpening(t *testing.T) {
	m, cmd := step(t, demoPicker(), demo, enter)
	if cmd != nil || m.Pick != Cancelled {
		t.Fatal("picked before the open tabs were known")
	}
	m, cmd = step(t, m, placesMsg{places: map[string]index.Place{"a": {Kind: index.Open}}})
	if cmd == nil || m.Pick != OpenHere || m.Chosen.ID != "A" || m.Place.Kind != index.Open {
		t.Errorf("pick = %v %v %v", m.Pick, m.Chosen.ID, m.Place)
	}
}

func TestPickerFitsTheScreen(t *testing.T) {
	entries := make(entriesMsg, 200)
	for i := range entries {
		entries[i] = entry(strings.Repeat("i", i+1), "💤 wide name "+strings.Repeat("n", 80), "line one\nline two \x1b[31m")
	}
	m, _ := step(t, demoPicker(), tea.WindowSizeMsg{Width: 60, Height: 12}, entries, placesMsg{})
	m.move(150)
	lines := strings.Split(m.Render(), "\n")
	if len(lines) != 12 {
		t.Errorf("%d lines on a 12 line screen", len(lines))
	}
	if strings.Contains(strings.Join(lines, ""), "\x1b[31m") {
		t.Error("a reply changed the terminal's color")
	}
}

func TestPickerStaysFastWithLongReplies(t *testing.T) {
	entries := make(entriesMsg, 50)
	for i := range entries {
		entries[i] = entry(strings.Repeat("i", i+1), "name", strings.Repeat("a long reply ", 2000))
	}
	m, _ := step(t, demoPicker(), tea.WindowSizeMsg{Width: 200, Height: 54}, entries, placesMsg{})
	start := time.Now()
	m.Render()
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Errorf("one frame took %s", took)
	}
}
