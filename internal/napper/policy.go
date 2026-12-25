package napper

import (
	"context"
	"errors"
	"time"

	"github.com/vatsalpatel/paperrex/internal/config"
	"github.com/vatsalpatel/paperrex/internal/human"
	"github.com/vatsalpatel/paperrex/internal/state"
	"github.com/vatsalpatel/paperrex/internal/termproto"
)

// EarlyAfter is enough idle time when memory is short or the work day is over.
const EarlyAfter = 5 * time.Minute

// Moment is what matters for naps besides the tabs themselves.
type Moment struct {
	Now time.Time
	// Swap is in bytes, and negative when it couldn't be read.
	Swap int64
	// DayOver is true for the one check that comes after the schedule's nap time.
	DayOver bool
}

func (m Moment) swapHigh(cfg config.Config) bool { return m.Swap > cfg.SwapLimit() }

// Early says whether EarlyAfter is enough on a server at this moment.
func (m Moment) Early(cfg config.Config, server string) bool {
	return m.endsDay(cfg, server) || cfg.Nap.Mode == "both" && m.swapHigh(cfg)
}

func (m Moment) endsDay(cfg config.Config, server string) bool {
	return m.DayOver && cfg.Schedule.Servers.Include(server)
}

// SwapHold says why pressure mode doesn't nap now.
func (m Moment) SwapHold(cfg config.Config) (string, bool) {
	if cfg.Nap.Mode != "pressure" || m.swapHigh(cfg) {
		return "", false
	}
	if m.Swap < 0 {
		return "can't read how much swap is used", true
	}
	return "swap is at " + human.GB(m.Swap) + ", naps start above " + human.GB(cfg.SwapLimit()), true
}

// choose adds a reason to every tab that passed the rules but has to wait. For
// swap, one tab naps per check, because it takes a moment to go down.
func (m Moment) choose(cfg config.Config, scan *Scan) {
	longest := -1
	for i, t := range scan.Tabs {
		server := t.Client.Server.Label
		longEnough := m.Now.Sub(t.Facts.UnusedSince()) >= cfg.NapAfter()
		if !t.MayNap() || m.endsDay(cfg, server) || cfg.Nap.Mode != "pressure" && longEnough {
			continue
		}
		if hold, ok := m.SwapHold(cfg); ok {
			scan.Tabs[i].Reasons = []string{hold}
			continue
		}
		if longest >= 0 && !t.Facts.UnusedSince().Before(scan.Tabs[longest].Facts.UnusedSince()) {
			scan.Tabs[i].Reasons = []string{waitsForSwap}
			continue
		}
		if longest >= 0 {
			scan.Tabs[longest].Reasons = []string{waitsForSwap}
		}
		longest = i
	}
}

const waitsForSwap = "swap is high, but a tab that has been idle longer goes first"

func (d *Daemon) moment(now time.Time) Moment {
	m := Moment{Now: now, Swap: -1}
	if d.Config.Nap.Mode != "idle" {
		swap, err := d.Swap()
		if err != nil {
			d.log("warning: reading swap: " + err.Error())
		} else {
			m.Swap = swap
		}
	}
	// A Mac that slept through both times has nothing left to nap for.
	nap := d.Config.Schedule.LastNap(now)
	m.DayOver = nap.After(d.lastTick) && nap.After(d.Config.Schedule.LastWake(now))
	return m
}

// startDay wakes what the schedule put to sleep. The nap record holds that, so
// it also works when the daemon was off at the time.
func (d *Daemon) startDay(ctx context.Context, scan Scan, now time.Time) {
	wake := d.Config.Schedule.LastWake(now)
	answered := map[string]bool{}
	for _, ref := range scan.Panes {
		answered[ref.Client.Server.Label] = true
	}
	naps, _ := d.Store.List()
	for _, nap := range naps {
		if !nap.UntilMorning || !wake.After(nap.NappedAt) {
			continue
		}
		if !answered[nap.Server] {
			// Its server may just be down, so this waits for it.
			continue
		}
		// One try only. The tab may be closed, or in use as a shell.
		if err := d.Store.Update(nap.ID, func(n *state.Nap) { n.UntilMorning = false }); err != nil {
			d.log("warning: " + err.Error())
			continue
		}
		where := human.OneLine(nap.Server + "/" + nap.Tab)
		if err := WakeScreen(ctx, scan, nap); err != nil {
			d.log("didn't wake " + where + ": " + err.Error())
			continue
		}
		d.log("woke " + where + ", the work day starts")
	}
}

var (
	ErrTabClosed = errors.New("its tab is closed")
	ErrNotAsleep = errors.New("its pane isn't on the sleeping screen, run prx wake there")
)

const wakeTimeout = 5 * time.Second

// WakeScreen presses w on a sleeping screen. It never types into a shell, where
// someone may have a command half written.
func WakeScreen(ctx context.Context, scan Scan, nap state.Nap) error {
	ref, ok := scan.Panes[nap.BlockID]
	if !ok {
		return ErrTabClosed
	}
	asleep, err := Sleeping(ctx, ref.Client, ref.Pane)
	if err != nil {
		return err
	}
	if !asleep {
		return ErrNotAsleep
	}
	if err := ref.Client.Key(ctx, ref.Pane, "w"); err != nil {
		return err
	}
	// The screen stays when the agent can't start, and says why.
	err = poll(ctx, wakeTimeout, func() (bool, error) {
		p, err := ref.Client.Processes(ctx, ref.Pane)
		return p.Foreground != nil && !isPrx(p.Foreground.Name), err
	})
	if err != nil {
		return errors.New("it didn't wake, its tab may say why: " + err.Error())
	}
	return nil
}

// alert speaks up once for every time an agent stays blocked for too long.
func (d *Daemon) alert(scan Scan, now time.Time) {
	limit := time.Duration(d.Config.Alerts.BlockedAfterMinutes) * time.Minute
	if limit == 0 {
		return
	}
	alerted := map[string]time.Time{}
	for _, t := range scan.Tabs {
		kind, since, blocked := t.Facts.NeedsUser()
		if !blocked || now.Sub(since) < limit {
			continue
		}
		alerted[t.Pane.BlockID] = since
		if d.alerted[t.Pane.BlockID].Equal(since) {
			continue
		}
		text := "blocked for " + human.Duration(now.Sub(since))
		if kind != "" {
			text += ", waiting for a " + human.OneLine(kind)
		}
		d.log(t.Where() + " is " + text)
		if d.Notify && !d.DryRun {
			d.Out.Write([]byte(termproto.Notify(human.OneLine(t.Pane.Tab)+" needs you", text)))
		}
	}
	d.alerted = alerted
}

func (d *Daemon) memoryLimit() int64 { return int64(d.Config.Alerts.MemoryGB * (1 << 30)) }

// alertMemory notifies once per pane. Memory that moves around the limit must
// not repeat it, so it has to drop to 80% first.
func (d *Daemon) alertMemory(scan Scan) {
	limit := d.memoryLimit()
	heavy := map[string]bool{}
	for _, t := range scan.Tabs {
		id := t.Pane.BlockID
		if limit == 0 || t.Memory < limit/5*4 || t.Memory < limit && !d.heavy[id] {
			continue
		}
		heavy[id] = true
		if d.heavy[id] {
			continue
		}
		d.log(t.Where() + " uses " + human.GB(t.Memory))
		if d.Notify && !d.DryRun {
			d.Out.Write([]byte(termproto.Notify(human.OneLine(t.Pane.Tab)+" uses "+human.GB(t.Memory), "with everything it started")))
		}
	}
	d.heavy = heavy
}

// markTabs fixes the names of tabs that fell asleep or woke up by some other
// way than this daemon, such as a sleeping screen from an older version. When
// names aren't marked it takes every mark away.
func (d *Daemon) markTabs(ctx context.Context, scan Scan) {
	for _, ref := range scan.Panes {
		want := ref.Asleep && d.Config.Nap.MarksName()
		if ref.Pane.Marked == want || ref.Asleep && !ref.Pane.Alone {
			continue
		}
		if err := ref.Client.Mark(ctx, ref.Pane, want); err != nil {
			d.log("warning: renaming " + human.OneLine(ref.Pane.Tab) + ": " + err.Error())
		}
	}
}

// rememberFocus drops panes that are gone.
func (d *Daemon) rememberFocus(scan Scan, now time.Time) error {
	before, looked := d.Store.Looked(), map[string]time.Time{}
	for id, ref := range scan.Panes {
		if ref.Pane.Focused {
			looked[id] = now
		} else if at, ok := before[id]; ok {
			looked[id] = at
		}
	}
	return d.Store.SaveLooked(looked)
}
