// Package index joins conversations on disk with the tabs they live or lived in.
package index

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/vatsalpatel/paperrex/internal/agent"
	"github.com/vatsalpatel/paperrex/internal/napper"
	"github.com/vatsalpatel/paperrex/internal/state"
)

type Entry struct {
	agent.Conversation
	Agent agent.Adapter
}

func Load(ctx context.Context, adapters []agent.Adapter) []Entry {
	var entries []Entry
	for _, a := range adapters {
		for _, c := range a.Conversations(ctx) {
			entries = append(entries, Entry{Conversation: c, Agent: a})
		}
	}
	slices.SortStableFunc(entries, func(a, b Entry) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	return entries
}

type Kind int

const (
	Nowhere Kind = iota
	Open
	Asleep
	Closed
)

// Place is where a conversation lives now, or where it was last seen.
type Place struct {
	Kind Kind
	// Tab is empty when no tab was ever recorded.
	Tab string
	// Labels holds every tab name it has had, for searching.
	Labels []string
	Pane   *napper.PaneRef
	Nap    *state.Nap
}

// Places maps lowercase conversation IDs to places.
func Places(scan napper.Scan, naps []state.Nap, history []state.Seen) map[string]Place {
	places := map[string]Place{}
	update := func(id string, change func(*Place)) {
		id = strings.ToLower(id)
		p := places[id]
		change(&p)
		places[id] = p
	}
	label := func(p *Place, tab string) {
		if tab != "" && !slices.Contains(p.Labels, tab) {
			p.Labels = append(p.Labels, tab)
		}
	}
	for _, seen := range history {
		update(seen.ConversationID, func(p *Place) {
			p.Kind, p.Tab = Closed, seen.Tab
			label(p, seen.Tab)
		})
	}
	for _, nap := range naps {
		update(nap.ConversationID, func(p *Place) {
			p.Kind, p.Tab, p.Nap = Asleep, nap.Tab, &nap
			if ref, ok := scan.Panes[nap.BlockID]; ok {
				p.Tab, p.Pane = ref.Pane.Tab, &ref
			} else {
				p.Kind = Closed
			}
			label(p, p.Tab)
		})
	}
	for _, t := range scan.Tabs {
		if t.Conversation() == "" {
			continue
		}
		update(t.Conversation(), func(p *Place) {
			p.Kind, p.Tab = Open, t.Pane.Tab
			p.Pane, p.Nap = &napper.PaneRef{Client: t.Client, Pane: t.Pane}, nil
			label(p, t.Pane.Tab)
		})
	}
	return places
}

func (e Entry) DisplayName(p Place) string {
	return cmp.Or(e.Name, p.Tab, e.Title, e.FirstPrompt, e.ID)
}

// Terms splits a query. A conversation matches when every term is somewhere in
// it.
func Terms(query string) []string { return strings.Fields(strings.ToLower(query)) }

// Missing returns the terms that the summary doesn't contain.
func (e Entry) Missing(p Place, terms []string) []string {
	text := strings.ToLower(strings.Join(append([]string{
		e.ID, e.Name, e.Title, e.FirstPrompt, e.LastReply, e.CWD, p.Tab,
	}, p.Labels...), "\n"))
	var missing []string
	for _, t := range terms {
		if !strings.Contains(text, t) {
			missing = append(missing, t)
		}
	}
	return missing
}

const (
	searchers = 4
	// Shorter terms are in nearly every conversation.
	minFullText = 3
)

// FullText returns the IDs of entries that match only once their whole text
// counts.
func FullText(ctx context.Context, entries []Entry, places map[string]Place, terms []string) map[string]bool {
	found := map[string]bool{}
	var mu sync.Mutex
	next := make(chan Entry)
	var wg sync.WaitGroup
	for range searchers {
		wg.Go(func() {
			for e := range next {
				missing := e.Missing(places[strings.ToLower(e.ID)], terms)
				short := slices.ContainsFunc(missing, func(t string) bool { return len(t) < minFullText })
				if len(missing) == 0 || short {
					continue
				}
				if !slices.Contains(e.Agent.Mentions(ctx, e.Conversation, missing), false) {
					mu.Lock()
					found[e.ID] = true
					mu.Unlock()
				}
			}
		})
	}
	for _, e := range entries {
		if ctx.Err() != nil {
			break
		}
		next <- e
	}
	close(next)
	wg.Wait()
	return found
}
