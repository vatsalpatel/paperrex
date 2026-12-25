// Package dash turns a scan into the rows that prx top shows.
package dash

import (
	"cmp"
	"slices"
	"time"

	"github.com/vatsalpatel/paperrex/internal/config"
	"github.com/vatsalpatel/paperrex/internal/human"
	"github.com/vatsalpatel/paperrex/internal/napper"
	"github.com/vatsalpatel/paperrex/internal/state"
)

type Group int

const (
	NeedsYou Group = iota
	Working
	Idle
	Asleep
	// Other holds panes without an agent. Only the tree shows them.
	Other
)

// Row is one pane.
type Row struct {
	BlockID string
	Server  string
	Session string
	Tab     string
	PID     int
	Program string

	Group Group
	State string
	Since time.Time
	// Note is what it waits for, or what it said last.
	Note string
	// NapAt is zero for a pane that won't nap by itself. Held says why.
	NapAt time.Time
	Held  string
	// Pinned means it was set to stay awake in the dashboard.
	Pinned bool
	Freed  int64
}

func (r Row) Where() string { return human.OneLine(r.Server + "/" + r.Session + "/" + r.Tab) }

type Snapshot struct {
	Rows     []Row
	Warnings []string
	// Napping is false when no daemon runs, so nothing naps by itself.
	Napping bool
	// Swap is negative when it doesn't matter for naps.
	Swap int64
	// Freed is what naps freed in the last week.
	Freed int64
}

type Input struct {
	Scan    napper.Scan
	Naps    []state.Nap
	Pins    []string
	Config  config.Config
	Napping bool
	Moment  napper.Moment
	// Reply returns the agent's last message.
	Reply func(napper.Tab) string
}

func Build(in Input) Snapshot {
	snap := Snapshot{Warnings: in.Scan.Warnings, Napping: in.Napping, Swap: in.Moment.Swap}
	agents := map[string]napper.Tab{}
	for _, t := range in.Scan.Tabs {
		agents[t.Pane.BlockID] = t
	}
	naps := map[string]state.Nap{}
	for _, n := range in.Naps {
		if !in.Scan.Running(n.ConversationID) {
			naps[n.BlockID] = n
		}
	}
	for id, ref := range in.Scan.Panes {
		row := Row{
			BlockID: id, Server: ref.Client.Server.Label, Session: ref.Pane.Session, Tab: ref.Pane.Tab,
			Group: Other, Pinned: slices.Contains(in.Pins, id),
		}
		if ref.Program != nil {
			row.PID, row.Program = ref.Program.PID, ref.Program.Name
		}
		nap, napped := naps[id]
		if t, ok := agents[id]; ok {
			row.fill(t, in)
		} else if napped {
			row.Group, row.State, row.Since, row.Freed = Asleep, "asleep", nap.NappedAt, nap.FreedBytes
			row.Note = nap.LastReply
			if !ref.Asleep {
				row.State = "at a shell"
			}
		}
		snap.Rows = append(snap.Rows, row)
	}
	slices.SortFunc(snap.Rows, compare)
	return snap
}

func (r *Row) fill(t napper.Tab, in Input) {
	r.Program = t.Agent.Name()
	r.State, r.Since = t.Facts.State(), t.Facts.IdleSince()
	kind, _, blocked := t.Facts.NeedsUser()
	switch {
	case blocked:
		r.Group, r.State, r.Note = NeedsYou, "blocked", kind
	case r.State == "error":
		r.Group = NeedsYou
	case t.Facts.Busy():
		r.Group = Working
		if r.State == "idle" || r.State == "done" {
			r.State = "background"
		}
	case r.State == "done":
		r.Group, r.State, r.Note = NeedsYou, "finished", in.Reply(t)
	default:
		r.Group = Idle
	}
	if r.Group == Working {
		return
	}
	blockers := t.Blockers(in.Config)
	switch {
	case len(blockers) > 0:
		r.Held = blockers[0]
	case !in.Config.Servers.Include(r.Server):
		r.Held = "the servers setting leaves out " + r.Server
	case in.Napping:
		if hold, ok := in.Moment.SwapHold(in.Config); ok {
			r.Held = hold
			return
		}
		r.NapAt = t.Facts.UnusedSince().Add(t.Facts.NapAfter(in.Config))
	}
}

func compare(a, b Row) int {
	urgency := func(r Row) int {
		switch r.State {
		case "blocked":
			return 0
		case "error":
			return 1
		}
		return 2
	}
	byAge := b.Since.Compare(a.Since)
	if a.Group == NeedsYou && a.State == "blocked" {
		// Whoever has waited longest comes first.
		byAge = -byAge
	}
	return cmp.Or(cmp.Compare(a.Group, b.Group), cmp.Compare(urgency(a), urgency(b)), byAge,
		cmp.Compare(a.Where(), b.Where()), cmp.Compare(a.BlockID, b.BlockID))
}
