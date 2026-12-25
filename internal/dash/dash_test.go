package dash

import (
	"strings"
	"testing"
	"time"

	"github.com/vatsalpatel/paperrex/internal/agent"
	"github.com/vatsalpatel/paperrex/internal/claude"
	"github.com/vatsalpatel/paperrex/internal/config"
	"github.com/vatsalpatel/paperrex/internal/napper"
	"github.com/vatsalpatel/paperrex/internal/rex"
	"github.com/vatsalpatel/paperrex/internal/state"
)

func TestBuild(t *testing.T) {
	now := time.Now()
	client := rex.NewClient(nil, rex.Server{Label: "local"})
	in := Input{
		Scan: napper.Scan{Panes: map[string]napper.PaneRef{}}, Config: config.Default(), Napping: true,
		Reply: func(t napper.Tab) string { return "said in " + t.Pane.Tab },
	}
	add := func(tab string, age time.Duration, change func(*napper.Facts), records ...rex.Status) {
		pane := rex.Pane{Session: "hq", Tab: tab, BlockID: tab}
		facts := napper.Facts{Server: "local", Session: "hq", Tab: tab, ShellBelow: true}
		for _, r := range records {
			r.UpdatedAt = now.Add(-age)
			facts.Statuses = append(facts.Statuses, r)
		}
		if change != nil {
			change(&facts)
		}
		in.Scan.Panes[tab] = napper.PaneRef{Client: client, Pane: pane, Program: &rex.Process{PID: 7, Name: "claude"}}
		in.Scan.Tabs = append(in.Scan.Tabs, napper.Tab{Client: client, Pane: pane, Agent: agent.Adapter(claude.New("/nowhere")), Facts: facts})
	}
	add("fresh", 10*time.Minute, nil, rex.Status{State: "idle"})
	add("draft", 2*time.Hour, func(f *napper.Facts) { f.ScreenRead, f.HasInput, f.Draft = true, true, "x" }, rex.Status{State: "idle"})
	add("busy", time.Minute, nil, rex.Status{State: "working"})
	add("task", time.Minute, nil, rex.Status{State: "done"}, rex.Status{State: "working", ID: "sub"})
	add("finished", 5*time.Minute, nil, rex.Status{State: "done"})
	add("blocked-new", time.Minute, nil, rex.Status{State: "blocked", Kind: "permission"})
	add("blocked-sub", time.Hour, nil, rex.Status{State: "working"}, rex.Status{State: "blocked", ID: "sub", Kind: "question"})
	for tab, asleep := range map[string]bool{"asleep": true, "left": false, "shell": false} {
		in.Scan.Panes[tab] = napper.PaneRef{Client: client, Pane: rex.Pane{Session: "hq", Tab: tab, BlockID: tab}, Asleep: asleep}
	}
	in.Naps = []state.Nap{
		{BlockID: "asleep", ConversationID: "a", NappedAt: now, FreedBytes: 5 << 20},
		{BlockID: "left", ConversationID: "b", NappedAt: now.Add(-time.Hour)},
		{BlockID: "gone", ConversationID: "c"},
	}

	var got []string
	rows := map[string]Row{}
	for _, r := range Build(in).Rows {
		got = append(got, r.Tab+"="+r.State)
		rows[r.Tab] = r
	}
	want := "blocked-sub=blocked blocked-new=blocked finished=finished busy=working task=background fresh=idle draft=idle asleep=asleep left=at a shell shell="
	if strings.Join(got, " ") != want {
		t.Errorf("got  %s\nwant %s", strings.Join(got, " "), want)
	}
	if rows["finished"].Note != "said in finished" || rows["blocked-sub"].Note != "question" {
		t.Errorf("notes: %+v", rows)
	}
	if !strings.Contains(rows["draft"].Held, "draft") || !rows["draft"].NapAt.IsZero() {
		t.Errorf("draft: %+v", rows["draft"])
	}

	in.Scan.Tabs[0].Facts.ResumeProblem, in.Napping = "", false
	for _, r := range Build(in).Rows {
		if !r.NapAt.IsZero() {
			t.Errorf("%s has a nap time without a daemon", r.Tab)
		}
	}
}

func TestNapTime(t *testing.T) {
	since := time.Now().Add(-10 * time.Minute)
	client := rex.NewClient(nil, rex.Server{Label: "local"})
	pane := rex.Pane{Tab: "a", BlockID: "a"}
	in := Input{Config: config.Default(), Napping: true, Scan: napper.Scan{
		Panes: map[string]napper.PaneRef{"a": {Client: client, Pane: pane}},
		Tabs: []napper.Tab{{Client: client, Pane: pane, Agent: claude.New("/nowhere"), Facts: napper.Facts{
			ShellBelow: true, Statuses: []rex.Status{{State: "idle", UpdatedAt: since}},
		}}},
	}}
	if got := Build(in).Rows[0].NapAt; !got.Equal(since.Add(time.Hour)) {
		t.Errorf("NapAt = %v", got)
	}
	in.Config.Servers = config.Servers{"work"}
	if r := Build(in).Rows[0]; !r.NapAt.IsZero() || !strings.Contains(r.Held, "servers setting") {
		t.Errorf("row = %+v", r)
	}
}
