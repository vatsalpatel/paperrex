package napper

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vatsalpatel/paperrex/internal/config"
	"github.com/vatsalpatel/paperrex/internal/rex"
	"github.com/vatsalpatel/paperrex/internal/state"
)

var noon = time.Date(2030, 1, 4, 12, 0, 0, 0, time.Local) // a Friday

func parsed(t *testing.T, yaml string) config.Config {
	t.Helper()
	c, err := config.Parse([]byte(yaml))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func idleTab(server, name string, idle time.Duration, now time.Time, reasons ...string) Tab {
	return Tab{
		Client: rex.NewClient(nil, rex.Server{Label: server}), Pane: rex.Pane{Tab: name, BlockID: name}, Reasons: reasons,
		Facts: Facts{Statuses: []rex.Status{{State: "idle", UpdatedAt: now.Add(-idle)}}},
	}
}

func TestChoose(t *testing.T) {
	const gb = 1 << 30
	for name, tc := range map[string]struct {
		yaml    string
		swap    int64
		dayOver bool
		want    string
	}{
		"idle mode ignores swap":        {"nap: {after_minutes: 60}", 9 * gb, false, "work-3h local-2h"},
		"pressure, swap low":            {"nap: {mode: pressure}", gb, false, ""},
		"pressure, swap unknown":        {"nap: {mode: pressure}", -1, false, ""},
		"pressure, one at a time":       {"nap: {mode: pressure}", 3 * gb, false, "work-3h"},
		"both, swap low":                {"nap: {mode: both}", gb, false, "work-3h local-2h"},
		"both, swap high adds one":      {"nap: {mode: both}", 3 * gb, false, "work-3h local-2h local-20m"},
		"day over":                      {"schedule: {enabled: true}", -1, true, "work-10m work-3h local-2h local-20m"},
		"day over on one server":        {"schedule: {enabled: true, servers: [work]}", -1, true, "work-10m work-3h local-2h"},
		"day over beats pressure hold":  {"{nap: {mode: pressure}, schedule: {enabled: true, servers: [work]}}", gb, true, "work-10m work-3h"},
		"limit follows the config file": {"nap: {mode: pressure, pressure_swap_gb: 0.5}", gb, false, "work-3h"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := parsed(t, tc.yaml)
			m := Moment{Now: noon, Swap: tc.swap, DayOver: tc.dayOver}
			scan := Scan{Tabs: []Tab{
				idleTab("work", "work-10m", 10*time.Minute, noon), idleTab("work", "work-3h", 3*time.Hour, noon),
				idleTab("local", "local-2h", 2*time.Hour, noon), idleTab("local", "local-20m", 20*time.Minute, noon),
				idleTab("local", "draft", 9*time.Hour, noon, "unsent draft"),
			}}
			// The rules hold back tabs that aren't idle for long enough.
			for i, tab := range scan.Tabs {
				tab.Facts.Early = m.Early(cfg, tab.Client.Server.Label)
				if tab.MayNap() && m.Now.Sub(tab.Facts.IdleSince()) < tab.Facts.NapAfter(cfg) {
					scan.Tabs[i].Reasons = []string{"too soon"}
				}
			}
			m.choose(cfg, &scan)
			var got []string
			for _, tab := range scan.Tabs {
				if tab.MayNap() {
					got = append(got, tab.Pane.Tab)
				}
			}
			if strings.Join(got, " ") != tc.want {
				t.Errorf("naps %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDayEndsOnce(t *testing.T) {
	d := Daemon{Napper: &Napper{Config: parsed(t, "schedule: {enabled: true}")}, Out: &bytes.Buffer{}}
	at := func(day, hour, minute int) time.Time { return time.Date(2030, 1, day, hour, minute, 0, 0, time.Local) }
	d.lastTick = at(4, 18, 58)
	for _, step := range []struct {
		now  time.Time
		want bool
	}{{at(4, 18, 59), false}, {at(4, 19, 0), true}, {at(4, 19, 1), false}, {at(7, 9, 5), false}, {at(8, 7, 0), true}, {at(9, 10, 0), false}} {
		if got := d.moment(step.now).DayOver; got != step.want {
			t.Errorf("%s: DayOver = %v", step.now, got)
		}
		d.lastTick = step.now
	}
}

func TestSwapReadFailureNapsNothing(t *testing.T) {
	d := Daemon{Napper: &Napper{Config: parsed(t, "nap: {mode: pressure}")}, Out: &bytes.Buffer{},
		Swap: func() (int64, error) { return 0, errors.New("no") }}
	if hold, ok := d.moment(noon).SwapHold(d.Config); !ok {
		t.Errorf("hold = %q", hold)
	}
}

func TestAlertsOncePerBlock(t *testing.T) {
	var out bytes.Buffer
	d := Daemon{Napper: &Napper{Config: parsed(t, "alerts: {blocked_after_minutes: 5}")}, Out: &out, Notify: true}
	blocked := func(since time.Time) Scan {
		tab := idleTab("work", "ad;min", 0, noon)
		tab.Facts.Statuses = []rex.Status{{State: "blocked", Kind: "permission", UpdatedAt: since}}
		return Scan{Tabs: []Tab{tab}}
	}
	for _, step := range []struct {
		scan Scan
		now  time.Time
		want int
	}{
		{blocked(noon), noon.Add(4 * time.Minute), 0},
		{blocked(noon), noon.Add(5 * time.Minute), 1},
		{blocked(noon), noon.Add(6 * time.Minute), 1},
		{Scan{}, noon.Add(7 * time.Minute), 1},
		{blocked(noon.Add(8 * time.Minute)), noon.Add(20 * time.Minute), 2},
	} {
		d.alert(step.scan, step.now)
		if got := strings.Count(out.String(), "\x1b]777;notify;ad,min needs you;blocked for "); got != step.want {
			t.Errorf("%s: %d alerts, want %d", step.now, got, step.want)
		}
	}
	d.DryRun = true
	out.Reset()
	d.alert(blocked(noon.Add(30*time.Minute)), noon.Add(time.Hour))
	if s := out.String(); strings.Contains(s, "\x1b") || !strings.Contains(s, "waiting for a permission") {
		t.Errorf("dry run wrote %q", s)
	}
}

func TestAlertsOncePerHeavyAgent(t *testing.T) {
	var out bytes.Buffer
	d := Daemon{Napper: &Napper{Config: parsed(t, "alerts: {memory_gb: 1}")}, Out: &out, Notify: true}
	for i, step := range []struct {
		mb   int64
		want int
	}{{900, 0}, {1100, 1}, {1200, 1}, {900, 1}, {1100, 1}, {700, 1}, {1100, 2}} {
		tab := idleTab("work", "infra", 0, noon)
		tab.Memory = step.mb << 20
		d.alertMemory(Scan{Tabs: []Tab{tab}})
		if got := strings.Count(out.String(), "\x1b]777;notify;infra uses 1.1 GB;"); got != step.want {
			t.Errorf("step %d: %d alerts, want %d", i, got, step.want)
		}
	}
	d.Config = config.Default()
	out.Reset()
	tab := idleTab("work", "infra", 0, noon)
	tab.Memory = 1 << 40
	if d.alertMemory(Scan{Tabs: []Tab{tab}}); out.Len() > 0 {
		t.Errorf("off, but wrote %q", out.String())
	}
}

func TestScheduleNapsAndWakes(t *testing.T) {
	w := newWorld(t)
	w.napper.Config.Schedule = parsed(t, "schedule: {enabled: true, days: [sun, mon, tue, wed, thu, fri, sat]}").Schedule
	// Moved around the real time, because tabs and naps carry real times.
	now := time.Now()
	w.napper.Config.Schedule.NapAt = now.Add(-time.Minute).Format("15:04")
	w.napper.Config.Schedule.WakeAt = now.Add(2 * time.Minute).Format("15:04")
	day := w.open("infra", demoID, "claude")
	var out bytes.Buffer
	run := func(ctx context.Context, args ...string) ([]byte, error) {
		if args[0] == "hosts" {
			return []byte(`{"home": {"endpoint": "` + w.endpoint + `"}}`), nil
		}
		return w.run(ctx, args...)
	}
	d := Daemon{Napper: w.napper, Run: run, Out: &out, Clock: func() time.Time { return now }, failed: map[string]failure{}, lastTick: now.Add(-5 * time.Minute)}

	d.tick(t.Context())
	naps, _ := w.napper.Store.List()
	if len(naps) != 1 || !naps[0].UntilMorning {
		t.Fatalf("naps = %+v\n%s", naps, out.String())
	}
	d.tick(t.Context())
	if w.foreground(day) != "prx" {
		t.Fatalf("woke too early\n%s", out.String())
	}
	now = now.Add(3 * time.Minute)
	w.napper.Config.KeepAwake = []string{"*"}
	d.tick(t.Context())
	w.awakeWith(day, demoID)
	if !strings.Contains(out.String(), "the work day starts") {
		t.Error(out.String())
	}
}

func TestFind(t *testing.T) {
	w := newWorld(t)
	w.transcript(demoID, "The bakery website is live.")
	w.transcript(otherID, "The walrus report is finished. "+strings.Repeat("long ", 200)+"private ending")
	third := strings.Replace(demoID, "1", "7", 1)
	w.transcript(third, "The bakery invoice is paid.")
	pane := w.shell("search", "FAKE_ASKED="+w.dir+"/asked.txt", "FAKE_PICK=invoice")

	w.typeLine(pane, "prx find walrus")
	w.eventually("the one match", func() bool {
		s := w.screen(pane)
		return strings.Contains(s, "1 of 1") && strings.Contains(s, "walrus report") && !strings.Contains(s, "invoice")
	})
	w.key(pane, "esc")
	w.eventually("the shell", func() bool { return w.foreground(pane) == "bash" })
	if w.exists("asked.txt") {
		t.Fatal("asked the agent while it's off")
	}

	w.writeConfig("find: {agent: true}")
	w.typeLine(pane, "clear; prx find what did we do for the bakery")
	w.eventually("the agent's pick", func() bool {
		s := w.screen(pane)
		return strings.Contains(s, "1 of 1") && strings.Contains(s, "claude picked") && strings.Contains(s, "because of invoice")
	})
	asked := w.read("asked.txt")
	if !strings.Contains(asked, "bakery website") || strings.Contains(asked, "private ending") {
		t.Errorf("the agent saw:\n%s", asked)
	}
	for _, flag := range []string{"--tools", "--no-session-persistence", "--strict-mcp-config", "--safe-mode"} {
		if !slices.Contains(strings.Fields(asked), flag) {
			t.Errorf("ran without %s", flag)
		}
	}
	w.key(pane, "enter")
	w.awakeWith(pane, third)
}

func TestSleepingTabsAreMarked(t *testing.T) {
	w := newWorld(t)
	w.napper.Config.Nap.Mark = "both"
	label := func(block string) string {
		tab := w.pane(block)
		if tab.Marked {
			return rex.SleepMark + tab.Tab
		}
		return tab.Tab
	}
	block := w.open("infra", demoID, "claude")
	if nap := w.nap(block); nap.Tab != "infra" {
		t.Errorf("the record says %q", nap.Tab)
	}
	if got := label(block); got != "💤 infra" {
		t.Errorf("asleep as %q", got)
	}
	w.key(block, "w")
	w.awakeWith(block, demoID)
	if got := label(block); got != "infra" {
		t.Errorf("awake as %q", got)
	}

	// The daemon puts right what others left behind.
	scan := func() Scan {
		s, err := w.napper.Scan(t.Context(), []*rex.Client{w.client})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	d := Daemon{Napper: w.napper, Out: &bytes.Buffer{}}
	if err := w.client.Mark(t.Context(), w.pane(block), true); err != nil {
		t.Fatal(err)
	}
	d.markTabs(t.Context(), scan())
	if got := label(block); got != "infra" {
		t.Errorf("a wrong mark stayed: %q", got)
	}
	w.napper.Config.Nap.Mark = "icon"
	w.nap(block)
	if got := label(block); got != "infra" {
		t.Errorf("marked while off: %q", got)
	}
	w.napper.Config.Nap.Mark = "both"
	d.markTabs(t.Context(), scan())
	if got := label(block); got != "💤 infra" {
		t.Errorf("not marked later: %q", got)
	}
	w.napper.Config.Nap.Mark = "icon"
	d.markTabs(t.Context(), scan())
	if got := label(block); got != "infra" {
		t.Errorf("still marked after turning it off: %q", got)
	}
	w.napper.Config.Nap.Mark = "both"
	d.markTabs(t.Context(), scan())
	w.key(block, "s")
	w.eventually("the plain name", func() bool { return label(block) == "infra" })
}

func TestLookingAtATabCounts(t *testing.T) {
	cfg := parsed(t, "nap: {after_minutes: 10}")
	f := idleTab("local", "a", time.Hour, noon).Facts
	f.ShellBelow = true
	if got := Evaluate(f, cfg, noon); len(got) != 0 {
		t.Fatalf("reasons = %q", got)
	}
	f.Looked = noon.Add(-3 * time.Minute)
	if got := Evaluate(f, cfg, noon); len(got) != 1 || got[0] != "you left it 3m ago, naps after 10m" {
		t.Errorf("reasons = %q", got)
	}
	f.Looked = noon.Add(-10 * time.Minute)
	if got := Evaluate(f, cfg, noon); len(got) != 0 {
		t.Errorf("reasons = %q", got)
	}

	d := Daemon{Napper: &Napper{Store: state.NewStore(t.TempDir())}}
	look := func(focused string, now time.Time, blocks ...string) map[string]time.Time {
		scan := Scan{Panes: map[string]PaneRef{}}
		for _, b := range blocks {
			scan.Panes[b] = PaneRef{Pane: rex.Pane{BlockID: b, Focused: b == focused}}
		}
		if err := d.rememberFocus(scan, now); err != nil {
			t.Fatal(err)
		}
		return d.Store.Looked()
	}
	look("a", noon, "a", "b")
	if got := look("b", noon.Add(time.Minute), "a", "b"); !got["a"].Equal(noon) || !got["b"].Equal(noon.Add(time.Minute)) {
		t.Errorf("looked = %v", got)
	}
	if got := look("b", noon.Add(2*time.Minute), "b"); len(got) != 1 {
		t.Errorf("a closed pane stayed: %v", got)
	}
}

func TestUnread(t *testing.T) {
	facts := func(status string, looked time.Time, focused bool) Facts {
		return Facts{Statuses: []rex.Status{{State: status, App: "claude-code", UpdatedAt: noon}}, Looked: looked, Focused: focused}
	}
	for name, tc := range map[string]struct {
		facts Facts
		want  bool
	}{
		"finished":            {facts("done", time.Time{}, false), true},
		"looked before":       {facts("done", noon.Add(-time.Minute), false), true},
		"looked after":        {facts("done", noon.Add(time.Minute), false), false},
		"being looked at now": {facts("done", time.Time{}, true), false},
		"idle":                {facts("idle", time.Time{}, false), false},
	} {
		if got := tc.facts.Unread(); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestUnreadLastsUntilSomebodyLooks(t *testing.T) {
	w := newWorld(t)
	block := w.open("infra", demoID, "claude")
	nap := w.nap(block)
	w.key(block, "s")
	w.eventually("the shell", func() bool { return w.foreground(block) == "bash" })
	nap.Unread = true
	if err := w.napper.Store.Save(nap); err != nil {
		t.Fatal(err)
	}
	w.typeLine(block, "prx sleep "+nap.ID)
	state := func() string {
		statuses, err := w.client.Status(t.Context(), w.pane(block))
		if err != nil || len(statuses) != 1 || statuses[0].App != "sleep" {
			return ""
		}
		return statuses[0].State
	}
	w.eventually("the unread mark", func() bool { return state() == "done" })
	if yes, err := Sleeping(t.Context(), w.client, w.pane(block)); !yes || err != nil {
		t.Errorf("not seen as asleep: %v", err)
	}
	w.focus(block, "in")
	w.eventually("the mark to go", func() bool { return state() == "idle" })
	w.eventually("the record", func() bool {
		saved, err := w.napper.Store.Load(nap.ID)
		return err == nil && !saved.Unread
	})
	if w.foreground(block) != "prx" {
		t.Error("looking woke it in prompt mode")
	}
	w.key(block, "enter")
	w.awakeWith(block, demoID)
}

func TestMarkSettingPicksTheIcon(t *testing.T) {
	for mark, app := range map[string]string{"icon": "sleep", "name": "paperrex", "both": "sleep"} {
		t.Run(mark, func(t *testing.T) {
			w := newWorld(t)
			w.writeConfig("nap: {mark: " + mark + "}")
			w.napper.Config.Nap.Mark = mark
			block := w.open("infra", demoID, "claude")
			w.nap(block)
			w.eventually("the status", func() bool {
				statuses, err := w.client.Status(t.Context(), w.pane(block))
				return err == nil && len(statuses) == 1 && statuses[0].App == app
			})
			if yes, err := Sleeping(t.Context(), w.client, w.pane(block)); !yes || err != nil {
				t.Errorf("not seen as asleep: %v", err)
			}
			if got := w.pane(block).Marked; got != (mark != "icon") {
				t.Errorf("name marked: %v", got)
			}
		})
	}
}

func TestConfigEditsApplyWhileRunning(t *testing.T) {
	w := newWorld(t)
	w.writeConfig("nap: {mark: icon}")
	path := filepath.Join(w.dir, "config", "paperrex", "config.yaml")
	block := w.open("infra", demoID, "claude")
	nap := w.nap(block)
	w.key(block, "s")
	w.eventually("the shell", func() bool { return w.foreground(block) == "bash" })
	// The screen looks at the config on every full minute of the nap.
	nap.NappedAt = time.Now().Add(-48 * time.Second)
	if err := w.napper.Store.Save(nap); err != nil {
		t.Fatal(err)
	}
	w.typeLine(block, "prx sleep "+nap.ID)
	app := func() string {
		statuses, err := w.client.Status(t.Context(), w.pane(block))
		if err != nil || len(statuses) != 1 {
			return ""
		}
		return statuses[0].App
	}
	w.eventually("the sleep icon", func() bool { return app() == "sleep" })

	var out bytes.Buffer
	d := Daemon{Napper: w.napper, Out: &out, Clock: time.Now, Watch: config.Watch(path)}
	check := func(text, wantLog string, marked bool) {
		t.Helper()
		w.writeConfig(text)
		old := time.Now().Add(-time.Minute)
		if err := os.Chtimes(path, old, old); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		d.reload()
		if !strings.Contains(out.String(), wantLog) {
			t.Errorf("log = %q", out.String())
		}
		scan, err := w.napper.Scan(t.Context(), []*rex.Client{w.client})
		if err != nil {
			t.Fatal(err)
		}
		d.markTabs(t.Context(), scan)
		if got := w.pane(block).Marked; got != marked {
			t.Errorf("%s: name marked: %v", text, got)
		}
	}
	check("nap: {mark: name}", "the config changed", true)
	check("nap: {mark: blue}", "keeping the old settings", true)
	check("nap: {mark: icon}", "the config changed", false)
	check("nap: {mark: name}", "the config changed", true)

	deadline := time.Now().Add(70 * time.Second)
	for app() != "paperrex" {
		if time.Now().After(deadline) {
			t.Fatalf("the icon didn't follow, app = %q", app())
		}
		time.Sleep(500 * time.Millisecond)
	}
}
