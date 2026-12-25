package ui

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/vatsalpatel/paperrex/internal/dash"
	"github.com/vatsalpatel/paperrex/internal/index"
	"github.com/vatsalpatel/paperrex/internal/napper"
	"github.com/vatsalpatel/paperrex/internal/rex"
)

var (
	esc   = tea.KeyPressMsg{Code: tea.KeyEscape}
	ctrlA = tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl}
)

func words(m Top, s string) Top {
	for _, r := range s {
		m, _ = feed(m, typed(string(r)))
	}
	return m
}

// searching has two tabs and three conversations. A is open in the tab "site".
func searching(calls *[]string) Top {
	m := demoTop(calls)
	m.Open = func(e index.Entry) (string, error) {
		*calls = append(*calls, "open "+e.ID)
		return "", nil
	}
	m.FullText = func(context.Context, []index.Entry, map[string]index.Place, []string) map[string]bool {
		return map[string]bool{"C": true}
	}
	m, _ = feed(m, shot(pane("site", dash.Idle), pane("beta", dash.Asleep), pane("server", dash.Other)), typed("/"), demo,
		placesMsg{places: map[string]index.Place{
			"a": {Kind: index.Open, Tab: "site", Pane: &napper.PaneRef{Pane: rex.Pane{BlockID: "site"}}},
			"b": {Kind: index.Closed, Tab: "old plumbing", Labels: []string{"old plumbing"}},
		}})
	return m
}

func TestSearchListsTabsThenConversations(t *testing.T) {
	m := searching(nil)
	s := m.Render()
	if !strings.Contains(s, "TABS") || !strings.Contains(s, "CONVERSATIONS") || strings.Contains(s, "server") {
		t.Error(s)
	}
	if strings.Contains(s, "website") {
		t.Error("an open conversation is listed twice")
	}
	if s := words(m, "website").Render(); strings.Contains(s, "TABS") || !strings.Contains(s, "● open") {
		t.Errorf("a conversation whose tab doesn't match has to show:\n%s", s)
	}
	if s := words(m, "plumbing").Render(); !strings.Contains(s, "closed tab") || strings.Contains(s, "notes") {
		t.Errorf("not found by its old tab name:\n%s", s)
	}
}

func TestSearchOpens(t *testing.T) {
	for _, tc := range []struct{ query, want string }{
		{"site", "jump site"}, {"beta", "wake beta,jump beta"}, {"plumbing", "open B"}, {"zzz", ""},
	} {
		var calls []string
		m, cmd := feed(words(searching(&calls), tc.query), enter)
		if cmd != nil {
			cmd()
		}
		if got := strings.Join(calls, ","); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.query, got, tc.want)
		}
		if tc.want != "" && m.search.on {
			t.Errorf("%s: the search stayed open", tc.query)
		}
	}
	var calls []string
	m := searching(&calls)
	m.Wake = func(string) (string, error) { return "", errors.New("no") }
	if _, cmd := feed(words(m, "beta"), enter); cmd().(doneMsg).err == nil || len(calls) != 0 {
		t.Errorf("jumped to a tab that didn't wake: %v", calls)
	}
}

func TestSearchKeysAreText(t *testing.T) {
	var calls []string
	m := words(searching(&calls), "q wnk")
	if len(calls) != 0 || !m.search.on || m.search.picker.query != "q wnk" {
		t.Errorf("calls %v, query %q", calls, m.search.picker.query)
	}
	m, _ = feed(m, tea.KeyPressMsg{Code: tea.KeyBackspace}, tea.PasteMsg{Content: "x\ny"})
	if m.search.picker.query != "q wnx y" {
		t.Errorf("query %q", m.search.picker.query)
	}
}

func TestSearchKeepsItsPlace(t *testing.T) {
	m := searching(nil)
	m, _ = feed(m, down)
	if l, _ := m.found(); l.key != "beta" {
		t.Fatalf("on %q", l.key)
	}
	back, _ := feed(m, esc)
	if back.search.on || back.selected != "beta" {
		t.Errorf("selected %q after esc", back.selected)
	}
	m, _ = feed(m, down)
	on, _ := m.found()
	if on.entry == nil {
		t.Fatalf("on %+v, not on a conversation", on)
	}
	m, _ = feed(m, shot(pane("new", dash.NeedsYou), pane("site", dash.Idle), pane("beta", dash.Asleep)))
	if l, _ := m.found(); l.key != on.key {
		t.Errorf("a new scan moved the cursor from %q to %q", on.key, l.key)
	}
	if l, _ := words(m, "o").found(); l.key == on.key {
		t.Error("typing didn't go back to the top")
	}
}

func TestSearchFullTextAndAfterClosing(t *testing.T) {
	m := words(searching(nil), "walrus")
	m, cmd := feed(m, searchMsg(m.search.picker.search))
	m, _ = feed(m, cmd())
	if s := m.Render(); !strings.Contains(s, "[in text]") {
		t.Error(s)
	}
	m, _ = feed(m, esc)
	if m, cmd := feed(m, demo); cmd != nil || m.search.on {
		t.Error("results that arrive after esc started a search")
	}
}

func TestSearchAsksClaude(t *testing.T) {
	m := searching(nil)
	asked := ""
	m.Ask = func(q string) ([]index.Match, string, error) {
		asked = q
		return []index.Match{{Entry: entry("Z", "picked one", ""), Why: "it fits"}}, "claude picked these", nil
	}
	if _, cmd := feed(m, ctrlA); cmd != nil {
		t.Error("asked about nothing")
	}
	m = words(m, "that thing")
	m, cmd := feed(m, ctrlA)
	if _, again := feed(m, ctrlA); again != nil {
		t.Error("asked twice")
	}
	answer := cmd()
	if asked != "that thing" || !strings.Contains(m.Render(), "asking Claude") {
		t.Errorf("asked %q", asked)
	}
	done, _ := feed(m, answer)
	if s := done.Render(); !strings.Contains(s, "it fits") || !strings.Contains(s, "claude picked these") {
		t.Error(s)
	}
	if l, _ := done.found(); l.entry == nil || l.entry.ID != "Z" {
		t.Errorf("on %+v", l)
	}
	if s := words(done, "s").Render(); strings.Contains(s, "picked one") {
		t.Error("the answer stayed after typing")
	}
	if late, _ := feed(words(m, "x"), answer); strings.Contains(late.Render(), "picked one") {
		t.Error("an answer to an older question showed up")
	}
}

func TestSearchFits(t *testing.T) {
	m, _ := feed(searching(nil), tea.WindowSizeMsg{Width: 60, Height: 12})
	for _, q := range []string{"", strings.Repeat("wide 💤 ", 30)} {
		lines := strings.Split(words(m, q).Render(), "\n")
		if len(lines) != 12 {
			t.Errorf("%d lines", len(lines))
		}
		for _, l := range lines {
			if lipgloss.Width(l) > 60 {
				t.Errorf("%d wide: %s", lipgloss.Width(l), l)
			}
		}
	}
}
