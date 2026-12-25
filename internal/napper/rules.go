package napper

import (
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vatsalpatel/paperrex/internal/agent"
	"github.com/vatsalpatel/paperrex/internal/config"
	"github.com/vatsalpatel/paperrex/internal/human"
	"github.com/vatsalpatel/paperrex/internal/rex"
)

// Facts is everything the nap rules look at for one agent pane.
type Facts struct {
	Server  string
	Session string
	Tab     string
	Focused bool
	// Pinned means the dashboard set it to stay awake.
	Pinned bool
	// Looked is when the pane was last seen in focus.
	Looked time.Time
	// Asked means the user wants this nap now. The rules about time and focus
	// guess whether someone still needs the tab, so they don't apply.
	Asked bool
	// ByPattern means it was asked for with a *, not by its own name.
	ByPattern bool
	// Early means EarlyAfter is enough idle time.
	Early      bool
	ShellBelow bool

	Statuses []rex.Status
	Own      *agent.OwnRecord

	// Resume problems, in words. Empty means the conversation can come back.
	ResumeProblem string

	// Jobs describes children that quitting would kill.
	Jobs []string

	// ScreenRead is false until the screen has been captured, which only happens
	// once every other rule has passed.
	ScreenRead bool
	HasInput   bool
	Draft      string
}

// Evaluate returns why a pane can't nap. No reasons means it can.
func Evaluate(f Facts, cfg config.Config, now time.Time) []string {
	var reasons []string
	skip := func(reason string) { reasons = append(reasons, reason) }

	busy := busyReasons(f)
	reasons = append(reasons, busy...)

	if len(busy) == 0 && !f.Asked {
		switch idle := now.Sub(f.UnusedSince()); {
		case f.IdleSince().IsZero():
			skip("can't tell how long it has been idle")
		case idle < f.NapAfter(cfg):
			wait := ", naps after " + human.Duration(f.NapAfter(cfg))
			if f.Looked.After(f.IdleSince()) {
				skip("you left it " + human.Duration(idle) + " ago" + wait)
			} else {
				skip("idle for " + human.Duration(idle) + wait)
			}
		}
	}
	for _, job := range f.Jobs {
		skip("running " + job)
	}
	if pattern, ok := cfg.KeepsAwake(f.Server, f.Session, f.Tab); ok {
		skip("keep_awake matches " + strconv.Quote(pattern))
	}
	if f.Pinned {
		skip("kept awake from prx top")
	}
	switch {
	case f.Focused && !f.Asked:
		skip("it's the focused pane of its session")
	case f.Focused && f.ByPattern:
		skip("it's the selected tab of its session, name it without * to nap it")
	}
	if f.ResumeProblem != "" {
		skip("can't be brought back: " + f.ResumeProblem)
	}
	if !f.ShellBelow {
		skip("no shell under it, so quitting would close the pane")
	}
	if f.ScreenRead {
		switch {
		case !f.HasInput:
			skip("can't see its input box")
		case f.Draft != "":
			skip("unsent draft in the input box")
		}
	}
	return reasons
}

func busyReasons(f Facts) []string {
	var reasons []string
	root := false
	tasks := 0
	for _, s := range f.Statuses {
		quiet := s.State == "idle" || s.State == "done"
		if s.ID != "" {
			if !quiet {
				tasks++
			}
			continue
		}
		root = true
		switch {
		case quiet:
		case s.State == "blocked" && s.Kind != "":
			reasons = append(reasons, "blocked, waiting on you ("+s.Kind+")")
		case s.State == "blocked":
			reasons = append(reasons, "blocked, waiting on you")
		default:
			reasons = append(reasons, s.State)
		}
	}
	if tasks > 0 {
		reasons = append(reasons, strconv.Itoa(tasks)+" background "+plural(tasks, "task")+" not finished")
	}
	switch {
	case f.Own != nil && !f.Own.Idle && len(reasons) == 0:
		reasons = append(reasons, "its own record says "+human.OneLine(f.Own.Status))
	case !root && f.Own == nil:
		reasons = append(reasons, "neither Rex nor its own record has a status for it")
	case !root && f.Own.Since.IsZero():
		reasons = append(reasons, "Rex has no status for it, and its own record has no time")
	}
	return reasons
}

// Blockers returns what would still stop a nap once the idle time is over.
func (t Tab) Blockers(cfg config.Config) []string {
	return Evaluate(t.Facts, cfg, t.Facts.UnusedSince().Add(t.Facts.NapAfter(cfg)))
}

func (f Facts) NapAfter(cfg config.Config) time.Duration {
	if f.Early {
		return min(EarlyAfter, cfg.NapAfter())
	}
	return cfg.NapAfter()
}

// NeedsUser says whether the agent or one of its subagents waits on the user,
// what for, and since when.
func (f Facts) NeedsUser() (string, time.Time, bool) {
	for _, s := range f.Statuses {
		if s.State == "blocked" {
			return s.Kind, s.UpdatedAt, true
		}
	}
	return "", time.Time{}, false
}

// Busy covers background tasks too.
func (f Facts) Busy() bool { return len(busyReasons(f)) > 0 }

// Unread says whether the agent finished and nobody looked since. Rex keeps
// saying done after a look, so that alone doesn't settle it.
func (f Facts) Unread() bool {
	done := slices.ContainsFunc(f.Statuses, func(s rex.Status) bool { return s.ID == "" && s.State == "done" })
	return done && !f.Focused && !f.Looked.After(f.IdleSince())
}

// UnusedSince starts over when the user looks at the pane.
func (f Facts) UnusedSince() time.Time {
	if f.Looked.After(f.IdleSince()) {
		return f.Looked
	}
	return f.IdleSince()
}

// IdleSince is the latest change that either Rex or the agent recorded.
func (f Facts) IdleSince() time.Time {
	var latest time.Time
	for _, s := range f.Statuses {
		if s.UpdatedAt.After(latest) {
			latest = s.UpdatedAt
		}
	}
	if f.Own != nil && f.Own.Since.After(latest) {
		latest = f.Own.Since
	}
	return latest
}

// State is a one-word summary for listings.
func (f Facts) State() string {
	for _, s := range f.Statuses {
		if s.ID == "" {
			return s.State
		}
	}
	if f.Own != nil {
		return human.OneLine(f.Own.Status)
	}
	return "unknown"
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

func resumeProblem(r *rex.ResumeRecord, a agent.Adapter, own *agent.OwnRecord) (string, string) {
	if r == nil {
		return "", "Rex has no resume record for it"
	}
	if !r.Trusted {
		reason := r.UntrustedReason
		if reason == "" {
			reason = "no reason given"
		}
		return "", "Rex doesn't trust its resume record (" + reason + ")"
	}
	id, ok := a.ConversationID(r.Command)
	if !ok {
		return "", "its resume command names no conversation"
	}
	if own != nil && !strings.EqualFold(own.ConversationID, id) {
		return "", "Rex and " + a.Name() + " disagree on which conversation it is"
	}
	if !a.Saved(id, r.Env) {
		return "", "the conversation isn't saved on disk"
	}
	return id, ""
}
