package napper

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vatsalpatel/paperrex/internal/agent"
	"github.com/vatsalpatel/paperrex/internal/claude"
	"github.com/vatsalpatel/paperrex/internal/config"
	"github.com/vatsalpatel/paperrex/internal/proc"
	"github.com/vatsalpatel/paperrex/internal/rex"
	"github.com/vatsalpatel/paperrex/internal/state"
)

const (
	demoID    = "11111111-2222-4333-8444-555555555555"
	otherID   = "99999999-2222-4333-8444-555555555555"
	helperRow = "101 100 1024 0:00.00 caffeinate -i -t 300\n"
	jobRow    = "102 100 1024 0:00.00 /bin/zsh -c source /Users/demo/.claude/shell-snapshots/s.sh && eval 'npm run dev'\n"
)

// fixture is what Rex and Claude say about one made-up pane. The defaults
// describe a Claude that may nap.
type fixture struct {
	process string
	status  string
	resume  string
	screen  string
	own     string
	extraPS string
	focused bool
	tab     string
	unsaved bool
	pinned  bool
}

func load(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "panes", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (f fixture) inspect(t *testing.T, cfg config.Config) (Tab, bool) {
	t.Helper()
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	home := t.TempDir()
	put := func(path, content string) {
		path = filepath.Join(home, ".claude", path)
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(content), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	if !f.unsaved {
		put("projects/-demo/"+demoID+".jsonl", "")
	}
	if f.own != "" {
		put("sessions/100.json", f.own)
	}
	pick := func(value, file string) string {
		if value == "" {
			return load(t, file)
		}
		return value
	}
	answers := map[string]string{
		"process":                pick(f.process, "process.json"),
		"program_status":         pick(f.status, "status_idle.json"),
		"program_resume_records": pick(f.resume, "resume.json"),
	}
	run := func(_ context.Context, args ...string) ([]byte, error) {
		if slices.Contains(args, "capture") {
			return []byte(pick(f.screen, "screen_empty.txt")), nil
		}
		out, ok := answers[args[len(args)-1]]
		if !ok {
			return nil, errors.New("unexpected call: " + strings.Join(args, " "))
		}
		return []byte(out), nil
	}
	tab := f.tab
	if tab == "" {
		tab = "demo"
	}
	n := Napper{Adapters: []agent.Adapter{claude.New(home)}, Config: cfg, Store: state.NewStore(t.TempDir())}
	if f.pinned {
		if err := n.Store.Pin("block:1", true); err != nil {
			t.Fatal(err)
		}
	}
	procs := proc.Parse([]byte("90 1 1024 0:00.01 -fish\n100 90 204800 0:01.00 claude\n" + f.extraPS))
	pane := rex.Pane{SessionID: "session:1", Session: "hq", BlockID: "block:1", Tab: tab, Focused: f.focused}
	now := time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)
	got, ok, err := n.Inspect(t.Context(), rex.NewClient(run, rex.Server{Label: "local", Endpoint: "unix:///nowhere"}), pane, procs, now)
	if err != nil {
		t.Fatal(err)
	}
	return got, ok
}

func statuses(records ...string) string { return `{"records":[` + strings.Join(records, ",") + `]}` }

func status(state, at, extra string) string {
	return `{"app":"claude-code","state":"` + state + `","updated_at":"2030-01-01T` + at + `:00Z","owner":{"pid":100,"name":"claude"}` + extra + `}`
}

func TestRules(t *testing.T) {
	keep := config.Default()
	keep.KeepAwake = []string{"le*"}
	keepPath, keepElsewhere := config.Default(), config.Default()
	keepPath.KeepAwake = []string{"local/hq/demo"}
	keepElsewhere.KeepAwake = []string{"work/hq/demo"}
	own := func(id, state, extra string) string {
		return `{"sessionId":"` + id + `","status":"` + state + `"` + extra + `}`
	}
	for name, tc := range map[string]struct {
		fixture
		cfg *config.Config
		// want holds one part of each expected reason, in order.
		want []string
	}{
		"idle long enough":            {},
		"done long enough":            {fixture: fixture{status: statuses(status("done", "10:00", ""))}},
		"pinned in the dashboard":     {fixture: fixture{pinned: true}, want: []string{"kept awake from prx top"}},
		"exactly at the limit":        {fixture: fixture{status: statuses(status("idle", "11:00", ""))}},
		"only helpers running":        {fixture: fixture{extraPS: helperRow}},
		"own record agrees":           {fixture: fixture{own: own(demoID, "idle", "")}},
		"finished subagent":           {fixture: fixture{status: statuses(status("idle", "10:00", ""), status("done", "09:00", `,"id":"sub"`))}},
		"idle too short":              {fixture: fixture{status: statuses(status("idle", "11:30", ""))}, want: []string{"idle for 30m, naps after 1h"}},
		"own record is fresher":       {fixture: fixture{own: own(demoID, "idle", `,"statusUpdatedAt":1893498600000`)}, want: []string{"idle for 10m"}},
		"working":                     {fixture: fixture{status: statuses(status("working", "10:00", ""))}, want: []string{"working"}},
		"error":                       {fixture: fixture{status: statuses(status("error", "10:00", ""))}, want: []string{"error"}},
		"blocked":                     {fixture: fixture{status: statuses(status("blocked", "09:00", `,"kind":"permission"`))}, want: []string{"blocked, waiting on you (permission)"}},
		"subagent working":            {fixture: fixture{status: statuses(status("idle", "09:00", ""), status("working", "09:00", `,"id":"sub"`))}, want: []string{"1 background task not finished"}},
		"no status, own record idle":  {fixture: fixture{status: statuses(), own: own(demoID, "idle", `,"statusUpdatedAt":1893495600000`)}},
		"no status, own record fresh": {fixture: fixture{status: statuses(), own: own(demoID, "idle", `,"statusUpdatedAt":1893498600000`)}, want: []string{"idle for 10m"}},
		"no status, own record busy":  {fixture: fixture{status: statuses(), own: own(demoID, "busy", `,"statusUpdatedAt":1893495600000`)}, want: []string{"its own record says busy"}},
		"no status, no time":          {fixture: fixture{status: statuses(), own: own(demoID, "idle", "")}, want: []string{"has no time"}},
		"no status, subagent working": {fixture: fixture{status: statuses(status("working", "09:00", `,"id":"sub"`)), own: own(demoID, "idle", `,"statusUpdatedAt":1893488400000`)}, want: []string{"1 background task"}},
		"no status anywhere":          {fixture: fixture{status: statuses()}, want: []string{"neither Rex nor its own record"}},
		"status of an old program": {
			fixture: fixture{status: `{"records":[{"state":"done","updated_at":"2030-01-01T09:00:00Z","owner":{"pid":77,"name":"claude"}}]}`},
			want:    []string{"neither Rex nor its own record"},
		},
		"own record disagrees": {fixture: fixture{own: own(demoID, "shell", "")}, want: []string{"its own record says shell"}},
		"background job":       {fixture: fixture{extraPS: helperRow + jobRow}, want: []string{"running zsh (pid 102)"}},
		"unsent draft":         {fixture: fixture{screen: "screen_draft.txt"}, want: []string{"unsent draft"}},
		"no input box":         {fixture: fixture{screen: "screen_menu.txt"}, want: []string{"can't see its input box"}},
		"keep awake":           {fixture: fixture{tab: "lead"}, cfg: &keep, want: []string{`keep_awake matches "le*"`}},
		"keep awake other tab": {fixture: fixture{tab: "demo"}, cfg: &keep},
		"keep awake by path":   {cfg: &keepPath, want: []string{`keep_awake matches "local/hq/demo"`}},
		"keep awake elsewhere": {cfg: &keepElsewhere},
		"focused":              {fixture: fixture{focused: true}, want: []string{"focused pane"}},
		"no shell under it":    {fixture: fixture{process: `{"foreground":{"pid":100,"name":"claude"},"last_exit":null}`}, want: []string{"no shell under it"}},
		"wrapped":              {fixture: fixture{process: `{"foreground":{"pid":100,"name":"claude"},"ancestors":[{"pid":95,"name":"nix"},{"pid":90,"name":"fish"}]}`}, want: []string{"no shell under it"}},
		"no resume record":     {fixture: fixture{resume: `{"records":[]}`}, want: []string{"no resume record"}},
		"untrusted record":     {fixture: fixture{resume: `{"records":[{"owner":{"pid":100},"chosen":true,"untrusted_reason":"flag_not_listed","command":["claude"]}]}`}, want: []string{"flag_not_listed"}},
		"another conversation": {fixture: fixture{own: own(otherID, "idle", "")}, want: []string{"disagree"}},
		"never prompted":       {fixture: fixture{unsaved: true}, want: []string{"isn't saved on disk"}},
		"several reasons":      {fixture: fixture{status: statuses(status("working", "11:59", "")), focused: true, extraPS: jobRow}, want: []string{"working", "running zsh", "focused pane"}},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := config.Default()
			if tc.cfg != nil {
				cfg = *tc.cfg
			}
			if strings.HasSuffix(tc.screen, ".txt") {
				tc.screen = load(t, tc.screen)
			}
			tab, ok := tc.inspect(t, cfg)
			if !ok {
				t.Fatal("not seen as an agent")
			}
			if len(tab.Reasons) != len(tc.want) {
				t.Fatalf("reasons = %q, want %q", tab.Reasons, tc.want)
			}
			for i, want := range tc.want {
				if !strings.Contains(tab.Reasons[i], want) {
					t.Errorf("reason %d = %q, want %q", i, tab.Reasons[i], want)
				}
			}
		})
	}
}

func TestShellPaneIsNotAnAgent(t *testing.T) {
	if _, ok := (fixture{process: `{"foreground":{"pid":90,"name":"fish","argv0":"-fish"}}`}).inspect(t, config.Default()); ok {
		t.Fatal("a shell was seen as an agent")
	}
}

func TestReadOnlyRefusesInput(t *testing.T) {
	var ran [][]string
	run := rex.ReadOnly(func(_ context.Context, args ...string) ([]byte, error) {
		ran = append(ran, args)
		return json.RawMessage(`{}`), nil
	})
	c := rex.NewClient(run, rex.Server{Endpoint: "unix:///nowhere"})
	if c.Send(t.Context(), rex.Pane{}, "/exit") == nil || c.Key(t.Context(), rex.Pane{}, "enter") == nil {
		t.Error("input went through")
	}
	if _, err := run(t.Context(), "-S", "x", "server", "stop"); err == nil {
		t.Error("server stop went through")
	}
	if _, err := run(t.Context(), "-S", "x", "block", "call", "-s", "s", "-b", "b", "write", "{}"); err == nil {
		t.Error("block write went through")
	}
	if len(ran) != 0 {
		t.Errorf("ran %v", ran)
	}
	if _, err := c.Processes(t.Context(), rex.Pane{}); err != nil {
		t.Error(err)
	}
}
