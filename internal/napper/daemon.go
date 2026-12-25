package napper

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/vatsalpatel/paperrex/internal/config"
	"github.com/vatsalpatel/paperrex/internal/human"
	"github.com/vatsalpatel/paperrex/internal/rex"
	"github.com/vatsalpatel/paperrex/internal/state"
)

type Daemon struct {
	*Napper
	// Run is made read-only on a dry run.
	Run    rex.Runner
	DryRun bool
	Out    io.Writer
	// Notify is false when Out isn't a terminal that shows notifications.
	Notify bool
	Swap   func() (int64, error)
	Clock  func() time.Time
	// Watch is nil when the config can't change.
	Watch *config.Watcher

	lastReport   string
	lastWarnings string
	lastProblem  string
	// failed holds agents that wouldn't quit. They're left alone until their
	// process changes.
	failed  map[string]failure
	alerted map[string]time.Time
	// heavy holds panes that already got a memory alert.
	heavy    map[string]bool
	lastTick time.Time
}

func (d *Daemon) Loop(ctx context.Context) error {
	if d.DryRun {
		d.Run = rex.ReadOnly(d.Run)
	}
	d.failed = map[string]failure{}
	d.lastTick = d.Clock()
	d.describe()
	for {
		d.reload()
		d.tick(ctx)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(d.Config.CheckInterval()):
		}
	}
}

func (d *Daemon) reload() {
	if d.Watch == nil {
		return
	}
	cfg, changed, err := d.Watch.Next(d.Clock())
	problem := ""
	if err != nil {
		problem = err.Error()
	}
	if problem != "" && problem != d.lastProblem {
		d.log("warning: " + problem)
	}
	d.lastProblem = problem
	if changed {
		d.Config = cfg
		d.log("the config changed")
		d.describe()
	}
}

func (d *Daemon) describe() {
	d.log("checking every " + d.Config.CheckInterval().String() + ", naps after " + human.Duration(d.Config.NapAfter()) + " idle")
	for _, line := range d.extras() {
		d.log(line)
	}
}

// extras describes settings that are off by default.
func (d *Daemon) extras() []string {
	var lines []string
	limit := human.GB(d.Config.SwapLimit())
	switch d.Config.Nap.Mode {
	case "pressure":
		lines = append(lines, "naps only while swap is above "+limit+", one tab per check")
	case "both":
		lines = append(lines, "naps after "+human.Duration(min(EarlyAfter, d.Config.NapAfter()))+" while swap is above "+limit+", one tab per check")
	}
	if s := d.Config.Schedule; s.Enabled {
		lines = append(lines, "ends the day at "+s.NapAt+" and wakes those tabs at "+s.WakeAt+" ("+strings.Join(s.Days, ", ")+")")
	}
	if n := d.Config.Alerts.BlockedAfterMinutes; n > 0 {
		lines = append(lines, "alerts when an agent is blocked for "+strconv.Itoa(n)+"m")
	}
	if d.Config.Alerts.MemoryGB > 0 {
		lines = append(lines, "alerts when an agent uses more than "+human.GB(d.memoryLimit()))
	}
	return lines
}

func (d *Daemon) tick(ctx context.Context) {
	now := d.Clock()
	m := d.moment(now)
	d.Early = func(server string) bool { return m.Early(d.Config, server) }
	scan, warnings, err := d.look(ctx)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		d.warn([]string{err.Error()})
		return
	}
	d.lastTick = now
	d.warn(append(warnings, scan.Warnings...))
	d.alert(scan, now)
	d.alertMemory(scan)
	m.choose(d.Config, &scan)
	if d.DryRun {
		d.report(scan)
		return
	}
	d.forgetWoken(scan)
	d.startDay(ctx, scan, now)
	d.markTabs(ctx, scan)
	servers := map[string]string{}
	for id, ref := range scan.Panes {
		servers[id] = ref.Client.Server.Label
	}
	if err := d.Store.TidyPins(servers, now); err != nil {
		d.warn([]string{"kept awake tabs: " + err.Error()})
	}
	if err := d.rememberFocus(scan, now); err != nil {
		d.warn([]string{"focus times: " + err.Error()})
	}
	if err := d.Store.Remember(scan.Seen(now)); err != nil {
		d.warn([]string{"history: " + err.Error()})
	}
	for _, t := range scan.Tabs {
		if ctx.Err() != nil {
			return
		}
		if !t.MayNap() || d.failed[t.Pane.BlockID].holds(t) {
			continue
		}
		where := t.Client.Server.Label + "/" + human.OneLine(t.Pane.Tab)
		nap, err := d.Nap(ctx, t)
		if _, ok := errors.AsType[ineligible](err); ok {
			d.log("not napping " + where + " yet: " + err.Error())
			continue
		}
		if err != nil {
			if _, ok := errors.AsType[refused](err); ok {
				d.failed[t.Pane.BlockID] = failure{t.Program.PID, time.Now()}
			}
			d.log("left " + where + " alone: " + err.Error())
			continue
		}
		if m.endsDay(d.Config, t.Client.Server.Label) {
			if err := d.Store.Update(nap.ID, func(n *state.Nap) { n.UntilMorning = true }); err != nil {
				d.log("warning: " + where + " won't wake in the morning: " + err.Error())
			}
		}
		d.log("napped " + where + ", freed " + human.Bytes(nap.FreedBytes))
	}
}

func (d *Daemon) look(ctx context.Context) (Scan, []string, error) {
	clients, warnings, err := d.Clients(ctx, d.Run)
	if err != nil {
		return Scan{}, nil, err
	}
	scan, err := d.Scan(ctx, clients)
	return scan, warnings, err
}

// forgetWoken drops records of conversations that are running again.
func (d *Daemon) forgetWoken(scan Scan) {
	naps, err := d.Store.List()
	if err != nil {
		d.warn([]string{err.Error()})
	}
	for _, nap := range naps {
		if scan.Running(nap.ConversationID) {
			d.Store.Delete(nap.ID)
		}
	}
}

func (s Scan) Running(conversationID string) bool {
	for _, t := range s.Tabs {
		if strings.EqualFold(t.Conversation(), conversationID) {
			return true
		}
	}
	return false
}

// Seen turns a scan into history entries.
func (s Scan) Seen(now time.Time) []state.Seen {
	var seen []state.Seen
	for _, t := range s.Tabs {
		if t.Conversation() == "" {
			continue
		}
		seen = append(seen, state.Seen{
			At:             now,
			Agent:          t.Agent.Name(),
			ConversationID: t.Conversation(),
			Server:         t.Client.Server.Label,
			Session:        t.Pane.Session,
			Tab:            t.Pane.Tab,
			BlockID:        t.Pane.BlockID,
			CWD:            t.Program.CWD,
		})
	}
	return seen
}

func (d *Daemon) warn(warnings []string) {
	text := strings.Join(warnings, "\n")
	if text != d.lastWarnings && text != "" {
		for _, w := range warnings {
			d.log("warning: " + w)
		}
	}
	d.lastWarnings = text
}

func (d *Daemon) log(line string) {
	fmt.Fprintln(d.Out, time.Now().Format("2006-01-02 15:04:05"), line)
}

// report prints when the set of tabs it would nap changes, so that idle times
// ticking up don't fill the pane.
func (d *Daemon) report(scan Scan) {
	key := "first"
	for _, t := range scan.Tabs {
		if t.MayNap() {
			key += " " + t.Pane.BlockID
		}
	}
	if key == d.lastReport {
		return
	}
	d.lastReport = key
	d.log("dry run, nothing is touched")
	fmt.Fprintln(d.Out)
	WriteReport(d.Out, scan, time.Now())
}

func WriteReport(out io.Writer, scan Scan, now time.Time) {
	var nap, skip []Tab
	var freed int64
	for _, t := range scan.Tabs {
		if t.MayNap() {
			nap = append(nap, t)
			freed += t.Memory
		} else {
			skip = append(skip, t)
		}
	}
	fmt.Fprintln(out, "Would nap "+strconv.Itoa(len(nap))+" of "+strconv.Itoa(len(scan.Tabs))+" agents, freeing about "+human.Bytes(freed))
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, t := range nap {
		fmt.Fprintln(w, strings.Join([]string{"  " + t.Where(), "idle " + human.Duration(now.Sub(t.Facts.IdleSince())), human.Bytes(t.Memory)}, "\t"))
	}
	w.Flush()
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Skipped "+strconv.Itoa(len(skip)))
	w = tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	for _, t := range skip {
		for i, reason := range t.Reasons {
			where := ""
			if i == 0 {
				where = t.Where()
			}
			fmt.Fprintln(w, "  "+where+"\t"+reason)
		}
	}
	w.Flush()
	fmt.Fprintln(out)
}

func (r PaneRef) Where() string {
	return human.OneLine(r.Client.Server.Label + "/" + r.Pane.Session + "/" + r.Pane.Tab)
}

func (t Tab) Where() string {
	return human.OneLine(t.Client.Server.Label + "/" + t.Pane.Session + "/" + t.Pane.Tab)
}

type failure struct {
	pid int
	at  time.Time
}

// holds is over once the agent has done something since. What it refused to
// quit over, such as a scheduled task, may be gone by then.
func (f failure) holds(t Tab) bool { return f.pid == t.Program.PID && !t.Facts.IdleSince().After(f.at) }
