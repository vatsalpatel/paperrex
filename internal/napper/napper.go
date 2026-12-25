// Package napper decides which agents may nap, and puts them to sleep.
package napper

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vatsalpatel/paperrex/internal/agent"
	"github.com/vatsalpatel/paperrex/internal/config"
	"github.com/vatsalpatel/paperrex/internal/human"
	"github.com/vatsalpatel/paperrex/internal/proc"
	"github.com/vatsalpatel/paperrex/internal/rex"
	"github.com/vatsalpatel/paperrex/internal/state"
	"github.com/vatsalpatel/paperrex/internal/termproto"
)

const (
	quitTimeout   = 10 * time.Second
	sleepTimeout  = 10 * time.Second
	typeTimeout   = 3 * time.Second
	pollInterval  = 200 * time.Millisecond
	maxReplyRunes = 4000
)

var shells = []string{
	"bash", "zsh", "fish", "nu", "sh", "ash", "dash", "ksh", "mksh", "oksh", "pdksh", "yash",
}

// ineligible is why a nap didn't start. The agent wasn't touched, so it can be
// tried again.
type ineligible string

func (e ineligible) Error() string { return string(e) }

type Napper struct {
	Adapters []agent.Adapter
	Config   config.Config
	Store    *state.Store
	// Executable is the prx that sleeping panes run.
	Executable string
	Processes  func(context.Context) (proc.Table, error)
	// Early says whether tabs on a server may nap after EarlyAfter right now. Nil
	// means no.
	Early func(server string) bool
}

// Tab is one agent pane and what the rules say about it.
type Tab struct {
	Client  *rex.Client
	Pane    rex.Pane
	Agent   agent.Adapter
	Program agent.Program
	Facts   Facts
	Memory  int64
	Reasons []string

	conversationID string
	resume         *rex.ResumeRecord
}

func (t Tab) MayNap() bool { return len(t.Reasons) == 0 }

// Inspect returns false when the pane doesn't run an agent.
func (n *Napper) Inspect(ctx context.Context, c *rex.Client, p rex.Pane, procs proc.Table, now time.Time) (Tab, bool, error) {
	running, err := c.Processes(ctx, p)
	if err != nil {
		return Tab{}, false, err
	}
	return n.inspect(ctx, c, p, running, procs, now, daemon)
}

func (n *Napper) inspect(ctx context.Context, c *rex.Client, p rex.Pane, running rex.Processes, procs proc.Table, now time.Time, who caller) (Tab, bool, error) {
	if running.Foreground == nil {
		return Tab{}, false, nil
	}
	fg := running.Foreground
	program := agent.Program{PID: fg.PID, Name: fg.Name, Argv0: fg.Argv0, Script: fg.Script, CWD: fg.CWD}
	adapter, ok := agent.Find(n.Adapters, program)
	if !ok {
		return Tab{}, false, nil
	}

	pins, err := n.Store.Pins()
	if err != nil {
		return Tab{}, false, err
	}
	statuses, err := c.Status(ctx, p)
	if err != nil {
		return Tab{}, false, err
	}
	records, err := c.ResumeRecords(ctx, p)
	if err != nil {
		return Tab{}, false, err
	}

	t := Tab{Client: c, Pane: p, Agent: adapter, Program: program, Memory: procs.TreeMemory(fg.PID)}
	var env []string
	if i := slices.IndexFunc(records, func(r rex.ResumeRecord) bool { return r.Chosen && r.Owner.PID == fg.PID }); i >= 0 {
		t.resume = &records[i]
		env = t.resume.Env
		if t.resume.CWD != "" {
			t.Program.CWD = t.resume.CWD
		}
	}

	t.Facts = Facts{
		Server:     c.Server.Label,
		Session:    p.Session,
		Tab:        p.Tab,
		Focused:    p.Focused,
		Pinned:     slices.Contains(pins, p.BlockID),
		Looked:     n.Store.Looked()[p.BlockID],
		Asked:      who != daemon,
		ByPattern:  who == pattern,
		Early:      n.Early != nil && n.Early(c.Server.Label),
		ShellBelow: len(running.Ancestors) > 0 && isShell(running.Ancestors[0].Name),
		// A done record outlives its process, so an old one may belong to an
		// earlier program in the same pane.
		Statuses: slices.DeleteFunc(statuses, func(s rex.Status) bool {
			return s.Owner != nil && s.Owner.PID != fg.PID
		}),
		Jobs: jobs(adapter, procs, t.Program, env),
	}
	if own, ok := adapter.OwnRecord(fg.PID, env); ok {
		t.Facts.Own = &own
	}
	if !procs.Has(fg.PID) {
		t.Facts.Jobs = append(t.Facts.Jobs, "a process that isn't in the process table")
	}
	t.conversationID, t.Facts.ResumeProblem = resumeProblem(t.resume, adapter, t.Facts.Own)

	t.Reasons = Evaluate(t.Facts, n.Config, now)
	if !t.MayNap() {
		return t, true, nil
	}
	// A capture carries the whole scrollback, so it comes last.
	screen, err := c.Screen(ctx, p)
	if err != nil {
		return Tab{}, false, err
	}
	t.Facts.ScreenRead = true
	t.Facts.Draft, t.Facts.HasInput = adapter.Draft(screen)
	t.Reasons = Evaluate(t.Facts, n.Config, now)
	return t, true, nil
}

func jobs(a agent.Adapter, procs proc.Table, p agent.Program, env []string) []string {
	var found []string
	for _, child := range procs.Children(p.PID) {
		if a.IsHelper(child, p.CWD, env) {
			continue
		}
		name, _, _ := strings.Cut(child.Command, " ")
		found = append(found, human.OneLine(filepath.Base(name))+" (pid "+strconv.Itoa(child.PID)+")")
	}
	return found
}

func isShell(name string) bool {
	return slices.Contains(shells, strings.TrimPrefix(filepath.Base(name), "-"))
}

// Nap quits the agent and starts the sleeping screen in its place. It looks at
// the pane again first, because the user may have come back to it.
func (n *Napper) Nap(ctx context.Context, t Tab) (state.Nap, error) { return n.nap(ctx, t, daemon) }

// NapNow doesn't wait for the idle time. Every rule that protects work holds.
func (n *Napper) NapNow(ctx context.Context, t Tab) (state.Nap, error) { return n.nap(ctx, t, user) }

// NapMatch is NapNow for a tab that only matched a pattern. It leaves the
// selected tab alone, also when it was selected a moment ago.
func (n *Napper) NapMatch(ctx context.Context, t Tab) (state.Nap, error) {
	return n.nap(ctx, t, pattern)
}

// caller is who wants a nap.
type caller int

const (
	daemon caller = iota
	user
	pattern
)

func (n *Napper) nap(ctx context.Context, t Tab, who caller) (state.Nap, error) {
	unlock, err := n.Store.NapLock()
	if err != nil {
		return state.Nap{}, err
	}
	defer unlock()
	if err := ctx.Err(); err != nil {
		return state.Nap{}, err
	}
	// Stopping halfway would leave a pane without its agent or a way back.
	ctx = context.WithoutCancel(ctx)
	t, err = n.refresh(ctx, t, who)
	if err != nil {
		return state.Nap{}, err
	}
	if !t.MayNap() {
		return state.Nap{}, ineligible(strings.Join(t.Reasons, "; "))
	}

	reply := []rune(t.LastReply())
	nap := state.Nap{
		ID:             state.NewID(),
		Agent:          t.Agent.Name(),
		ConversationID: t.conversationID,
		Command:        t.resume.Command,
		Env:            t.resume.Env,
		CWD:            t.Program.CWD,
		Server:         t.Client.Server.Label,
		SessionID:      t.Pane.SessionID,
		Session:        t.Pane.Session,
		Tab:            t.Pane.Tab,
		BlockID:        t.Pane.BlockID,
		LastReply:      string(reply[max(len(reply)-maxReplyRunes, 0):]),
		IdleSince:      t.Facts.IdleSince(),
		NappedAt:       time.Now(),
		FreedBytes:     t.Memory,
		Unread:         t.Facts.Unread(),
	}
	// Rex drops its resume record when the agent exits, so this has to be on
	// disk before the agent quits.
	if err := n.Store.Save(nap); err != nil {
		return state.Nap{}, err
	}
	if sent, err := n.quit(ctx, t); err != nil {
		if sent {
			// It may still quit, and then this record is the way back. If it
			// doesn't, the daemon drops the record at its next check.
			return state.Nap{}, err
		}
		return state.Nap{}, errors.Join(err, n.Store.Delete(nap.ID))
	}

	// The leading space keeps the command out of shell history.
	if err := TypeLine(ctx, t.Client, t.Pane, " "+shellQuote(n.Executable)+" sleep "+nap.ID); err != nil {
		return nap, err
	}
	err = n.waitFor(ctx, t, sleepTimeout, func(p rex.Processes) bool {
		return p.Foreground != nil && isPrx(p.Foreground.Name)
	})
	if err != nil {
		return nap, errors.New("the agent quit but the sleeping screen didn't start, run prx wake in that pane: " + err.Error())
	}
	n.replaceOlder(nap)
	// Only the total in the dashboard misses it if this fails.
	n.Store.AddFreed(nap.NappedAt, nap.FreedBytes)
	if n.Config.Nap.MarksName() && t.Pane.Alone && !t.Pane.Marked {
		// The daemon tries again if this fails.
		t.Client.Mark(ctx, t.Pane, true)
	}
	return nap, nil
}

// replaceOlder drops records left behind in the same pane, for example by
// someone who left the sleeping screen and resumed by hand.
func (n *Napper) replaceOlder(nap state.Nap) {
	naps, _ := n.Store.List()
	for _, old := range naps {
		if old.BlockID == nap.BlockID && old.ID != nap.ID {
			n.Store.Delete(old.ID)
		}
	}
}

func (n *Napper) refresh(ctx context.Context, t Tab, who caller) (Tab, error) {
	panes, err := t.Client.Panes(ctx)
	if err != nil {
		return Tab{}, err
	}
	i := slices.IndexFunc(panes, func(p rex.Pane) bool { return p.BlockID == t.Pane.BlockID })
	if i < 0 {
		return Tab{}, errors.New("the pane is gone")
	}
	procs, err := n.Processes(ctx)
	if err != nil {
		return Tab{}, err
	}
	running, err := t.Client.Processes(ctx, panes[i])
	if err != nil {
		return Tab{}, err
	}
	fresh, ok, err := n.inspect(ctx, t.Client, panes[i], running, procs, time.Now(), who)
	if err != nil {
		return Tab{}, err
	}
	if !ok || fresh.Program.PID != t.Program.PID {
		return Tab{}, errors.New("the pane runs something else now")
	}
	return fresh, nil
}

// refused means the agent didn't take the quit command, so trying again would
// only bother whoever uses it.
type refused string

func (r refused) Error() string { return string(r) }

// quit also says whether the agent may have got the command.
func (n *Napper) quit(ctx context.Context, t Tab) (bool, error) {
	command := t.Agent.QuitCommand()
	if err := t.Client.Send(ctx, t.Pane, command); err != nil {
		return false, err
	}
	// Enter goes in only once the box holds the command and nothing else, in
	// case the user typed at the same moment.
	err := poll(ctx, typeTimeout, func() (bool, error) {
		screen, err := t.Client.Screen(ctx, t.Pane)
		if err != nil {
			return false, err
		}
		draft, ok := t.Agent.Draft(screen)
		return ok && draft == command, nil
	})
	if err != nil {
		return false, refused("typed " + command + " but didn't see it alone in the input box, so didn't press enter")
	}
	if err := t.Client.Key(ctx, t.Pane, "enter"); err != nil {
		return true, err
	}
	asked, stops := false, ""
	err = poll(ctx, quitTimeout, func() (bool, error) {
		p, err := t.Client.Processes(ctx, t.Pane)
		if err != nil {
			return false, err
		}
		if p.Foreground != nil && p.Foreground.PID != t.Program.PID {
			return isShell(p.Foreground.Name), nil
		}
		screen, err := t.Client.Screen(ctx, t.Pane)
		if err != nil {
			return false, err
		}
		stops, asked = t.Agent.ExitQuestion(screen)
		return asked, nil
	})
	if asked {
		return n.cancelQuit(ctx, t, stops)
	}
	if err != nil {
		return true, refused("sent " + command + " but the pane isn't back at a shell: " + err.Error())
	}
	return true, nil
}

// cancelQuit closes the agent's question about quitting. Left open, the next
// Enter in the tab would stop what the question is about.
func (n *Napper) cancelQuit(ctx context.Context, t Tab, stops string) (bool, error) {
	why := t.Agent.Name() + " asked before quitting"
	if stops != "" {
		why = "quitting would stop: " + human.OneLine(stops)
	}
	if err := t.Client.Key(ctx, t.Pane, "escape"); err != nil {
		return true, refused(why + ". Its question is still open: " + err.Error())
	}
	err := poll(ctx, typeTimeout, func() (bool, error) {
		screen, err := t.Client.Screen(ctx, t.Pane)
		if err != nil {
			return false, err
		}
		_, box := t.Agent.Draft(screen)
		return box, nil
	})
	if err != nil {
		return true, refused(why + ". Its question may still be open, look at the tab")
	}
	return false, refused(why)
}

func TypeLine(ctx context.Context, c *rex.Client, p rex.Pane, line string) error {
	if err := c.Send(ctx, p, line); err != nil {
		return err
	}
	return c.Key(ctx, p, "enter")
}

// AtShell says whether a pane showed a shell when it was scanned.
func (r PaneRef) AtShell() bool { return r.Program != nil && isShell(r.Program.Name) }

func WaitForShell(ctx context.Context, c *rex.Client, p rex.Pane) error {
	return poll(ctx, quitTimeout, func() (bool, error) {
		running, err := c.Processes(ctx, p)
		return running.Foreground != nil && isShell(running.Foreground.Name), err
	})
}

func (n *Napper) waitFor(ctx context.Context, t Tab, timeout time.Duration, done func(rex.Processes) bool) error {
	return poll(ctx, timeout, func() (bool, error) {
		p, err := t.Client.Processes(ctx, t.Pane)
		if err != nil {
			return false, err
		}
		return done(p), nil
	})
}

func poll(ctx context.Context, timeout time.Duration, done func() (bool, error)) error {
	deadline := time.Now().Add(timeout)
	for {
		ok, err := done()
		if err != nil || ok {
			return err
		}
		if time.Now().After(deadline) {
			return errors.New("gave up after " + timeout.String())
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollInterval):
		}
	}
}

func isPrx(name string) bool { return filepath.Base(name) == "prx" }

// shellQuote works in fish as well as in POSIX shells, as long as the path has
// no backslash.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Sleeping says whether a pane shows the sleeping screen.
func Sleeping(ctx context.Context, c *rex.Client, p rex.Pane) (bool, error) {
	running, err := c.Processes(ctx, p)
	if err != nil {
		return false, err
	}
	return asleep(ctx, c, p, running)
}

func asleep(ctx context.Context, c *rex.Client, p rex.Pane, running rex.Processes) (bool, error) {
	if running.Foreground == nil || !isPrx(running.Foreground.Name) {
		return false, nil
	}
	statuses, err := c.Status(ctx, p)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(statuses, func(s rex.Status) bool { return s.App == termproto.SleepApp || s.App == termproto.PlainApp }), nil
}

func (t Tab) HasResumeRecord() bool { return t.resume != nil }

// Conversation returns "" when neither Rex nor the agent names one.
func (t Tab) Conversation() string {
	if t.conversationID != "" {
		return t.conversationID
	}
	if t.resume != nil {
		if id, ok := t.Agent.ConversationID(t.resume.Command); ok {
			return id
		}
	}
	if t.Facts.Own != nil {
		return t.Facts.Own.ConversationID
	}
	return ""
}

func (t Tab) LastReply() string {
	var env []string
	if t.resume != nil {
		env = t.resume.Env
	}
	return t.Agent.LastReply(t.Conversation(), env)
}
