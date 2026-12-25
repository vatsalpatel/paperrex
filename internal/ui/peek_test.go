package ui

import (
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/vatsalpatel/paperrex/internal/dash"
)

func TestPeekScrollsAndLeaves(t *testing.T) {
	var calls []string
	m := demoTop(&calls)
	m.Peek = func(string) (string, error) {
		return "first line\x1b[31m\n" + strings.Repeat("some long words here ", 60) + "\nlast line", nil
	}
	m, _ = feed(m, tea.WindowSizeMsg{Width: 40, Height: 10}, shot(pane("infra", dash.Asleep)))
	m, cmd := feed(m, typed("p"))
	m, _ = feed(m, cmd())
	s := m.Render()
	if !strings.Contains(s, "first line") || !strings.Contains(s, "more below") || strings.Contains(s, "last line") {
		t.Error(s)
	}
	for range 50 {
		m, _ = feed(m, down)
	}
	s = m.Render()
	if !strings.Contains(s, "last line") || strings.Contains(s, "more below") {
		t.Error(s)
	}
	lines := strings.Split(s, "\n")
	if len(lines) != 10 {
		t.Errorf("%d lines", len(lines))
	}
	for _, l := range lines {
		if lipgloss.Width(l) > 40 {
			t.Errorf("too wide: %q", l)
		}
	}
	back, cmd := feed(m, esc)
	if cmd != nil || !strings.Contains(back.Render(), "ASLEEP") {
		t.Error("esc didn't go back to the list")
	}
	if _, cmd = feed(m, enter); cmd == nil || cmd() == nil || calls[0] != "jump infra" {
		t.Errorf("calls %v", calls)
	}
}

func TestCloseAsksFirst(t *testing.T) {
	var calls []string
	losses := []string{"unsent draft in the input box"}
	m := demoTop(&calls)
	m.Losses = func(string) ([]string, error) { return losses, nil }
	m.Close = func(id string) (string, error) {
		calls = append(calls, "close "+id)
		return "closed", nil
	}
	m, _ = feed(m, shot(pane("infra", dash.Idle)))
	m, cmd := feed(m, typed("x"))
	m, _ = feed(m, cmd())
	if s := m.Render(); !strings.Contains(s, "unsent draft") || !strings.Contains(s, "y close") {
		t.Fatal(s)
	}

	for _, key := range []tea.Msg{typed("n"), typed("x"), enter, esc} {
		kept, _ := feed(m, key)
		if len(calls) != 0 || len(kept.busy) != 0 || !strings.Contains(kept.Render(), "kept ") {
			t.Fatalf("%v: calls %v", key, calls)
		}
	}

	losses = append(losses, "running go test")
	again, cmd := feed(m, typed("y"))
	again, _ = feed(again, cmd())
	if s := again.Render(); len(calls) != 0 || !strings.Contains(s, "running go test") {
		t.Fatalf("closed although a job started: %v\n%s", calls, s)
	}
	again, cmd = feed(again, typed("y"))
	if again, _ = feed(again, cmd()); len(calls) != 1 || len(again.busy) != 0 {
		t.Errorf("calls %v, busy %v", calls, again.busy)
	}
}

func TestCloseThatCantLook(t *testing.T) {
	m := demoTop(nil)
	m.Losses = func(string) ([]string, error) { return nil, errors.New("the pane is gone") }
	m, _ = feed(m, shot(pane("infra", dash.Idle), pane("server", dash.Other)))
	m, cmd := feed(m, typed("x"))
	m, _ = feed(m, cmd())
	if m.doomed.block != "" || len(m.busy) != 0 || !strings.Contains(m.Render(), "the pane is gone") {
		t.Error(m.Render())
	}
}
