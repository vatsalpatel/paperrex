package napper

import (
	"encoding/json"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vatsalpatel/paperrex/internal/rex"
	"github.com/vatsalpatel/paperrex/internal/state"
)

// prx runs a command the way an agent in a pane would.
func (w *world) prx(block string, args ...string) (string, error) {
	cmd := exec.CommandContext(w.t.Context(), w.dir+"/bin/prx", args...)
	cmd.Dir = w.dir + "/project"
	cmd.Env = append(w.env(), "PATH="+w.dir+"/bin:/usr/bin:/bin", "XDG_STATE_HOME="+w.dir+"/state",
		"XDG_CONFIG_HOME="+w.dir+"/config", "CLAUDE_CONFIG_DIR="+w.dir+"/claude", "REX_BLOCK="+block)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

type listed struct {
	Daemon   *bool `json:"daemon_running"`
	Warnings []string
	Tabs     []struct {
		ID, Tab, Conversation, Group, State, Folder string
		Memory                                      int64 `json:"memory_bytes"`
	}
}

func (w *world) list() listed {
	w.t.Helper()
	out, err := w.prx("", "ls", "--json")
	var l listed
	if err != nil || json.Unmarshal([]byte(out), &l) != nil {
		w.t.Fatalf("%s, %v", out, err)
	}
	return l
}

func TestOrchestratorCommands(t *testing.T) {
	w := newWorld(t)
	one, two := w.open("docs one", demoID, "claude"), w.open("docs two", otherID, "claude")

	l := w.list()
	if l.Daemon == nil || *l.Daemon || l.Warnings == nil || len(l.Warnings) != 0 || len(l.Tabs) != 2 {
		t.Fatalf("%+v", l)
	}
	for _, tab := range l.Tabs {
		if tab.Group == "" || tab.Group == "asleep" || tab.Memory == 0 || tab.Folder != w.dir+"/project" || tab.Conversation == "" {
			t.Errorf("%+v", tab)
		}
	}

	expect := func(ok bool, want string, args ...string) {
		t.Helper()
		out, err := w.prx("", args...)
		if (err == nil) != ok || !strings.Contains(out, want) {
			t.Errorf("prx %s: %v\n%s\nwant %q", strings.Join(args, " "), err, out, want)
		}
	}
	expect(true, "Reply in docs one.", "peek", "docs one")
	expect(true, "Reply in docs two.", "peek", two)
	expect(false, "several tabs match", "peek", "docs*")
	expect(false, "nothing was napped", "nap", "docs one", "nope")
	if out, err := w.prx(one, "nap", "docs one"); err == nil || !strings.Contains(out, "it's the tab that asked") {
		t.Errorf("napped itself: %s", out)
	}

	if err := w.client.Focus(t.Context(), w.pane(one)); err != nil {
		t.Fatal(err)
	}
	expect(false, "didn't nap local/test/docs one: it's the selected tab", "nap", "docs*")
	if w.foreground(one) != "claude" || w.foreground(two) != "prx" {
		t.Errorf("one runs %s, two runs %s", w.foreground(one), w.foreground(two))
	}
	expect(true, "napped local/test/docs one", "nap", "local/test/Docs one")
	expect(true, "asleep already", "nap", "docs two")
	for _, tab := range w.list().Tabs {
		if tab.Group != "asleep" {
			t.Errorf("%+v", tab)
		}
	}
	expect(true, "Reply in docs one.", "peek", "docs one")
	expect(false, "several sleeping tabs match", "wake", "docs*")
	expect(true, "woke docs two", "wake", "local/*/docs two")
	w.awakeWith(two, otherID)
	expect(true, "woke local/test/docs one", "open", "--background", demoID)
	w.awakeWith(one, demoID)
}

func TestOpenNeverStartsASecondCopy(t *testing.T) {
	w := newWorld(t)
	bin := w.server.Path
	w.stopServer()
	w.path = w.dir + "/bin:"
	w.startServer(bin)
	w.transcript(otherID, "The walrus report is finished.")
	block := w.shell("lead")

	out, err := w.prx(block, "find", "--json", "walrus")
	if err != nil || !strings.Contains(out, otherID) || !strings.Contains(out, `"place": "closed"`) {
		t.Fatalf("%s, %v", out, err)
	}
	if out, err := w.prx(block, "find", "--json", "zebra"); err != nil || !strings.Contains(out, `"matches": []`) {
		t.Errorf("%s, %v", out, err)
	}

	before, _ := w.client.Panes(t.Context())
	var wg sync.WaitGroup
	outs := make([]string, 2)
	for i := range outs {
		wg.Go(func() { outs[i], _ = w.prx(block, "open", "--background", otherID) })
	}
	wg.Wait()
	after, _ := w.client.Panes(t.Context())
	if len(after) != len(before)+1 {
		t.Fatalf("%d tabs, then %d: %q", len(before), len(after), outs)
	}
	// On a busy machine the second one may still find it starting.
	refused := func(s string) bool {
		return strings.Contains(s, "open already") || strings.Contains(s, "still starting")
	}
	if !slices.ContainsFunc(outs, func(s string) bool { return strings.HasPrefix(s, "opened ") }) || !slices.ContainsFunc(outs, refused) {
		t.Errorf("%q", outs)
	}
	for _, p := range after {
		isNew := !slices.ContainsFunc(before, func(b rex.Pane) bool { return b.BlockID == p.BlockID })
		if isNew && p.Focused {
			t.Error("the new tab took the focus")
		}
	}
}

func TestPatternSparesATabSelectedMeanwhile(t *testing.T) {
	w := newWorld(t)
	block := w.open("docs", demoID, "claude")
	seen := w.tab(block)
	if err := w.client.Focus(t.Context(), w.pane(block)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.napper.NapMatch(t.Context(), seen); err == nil || !strings.Contains(err.Error(), "selected tab") {
		t.Errorf("err = %v", err)
	}
	if w.foreground(block) != "claude" {
		t.Error("claude is gone")
	}
}

func TestOpenWaitsForASlowStart(t *testing.T) {
	w := newWorld(t)
	w.transcript(otherID, "The walrus report is finished.")
	lead, slow := w.shell("lead"), w.shell("slow")
	w.typeLine(slow, "sleep 300")
	w.eventually("a slow start", func() bool { return w.foreground(slow) == "sleep" })
	begin := func(ago time.Duration) {
		t.Helper()
		if err := w.napper.Store.StartOpening(otherID, state.Opening{BlockID: slow, At: time.Now().Add(-ago)}); err != nil {
			t.Fatal(err)
		}
	}
	begin(time.Minute)
	before, _ := w.client.Panes(t.Context())
	if out, err := w.prx(lead, "open", "--background", otherID); err == nil || !strings.Contains(out, "still starting, in local/test/slow") {
		t.Errorf("%s, %v", out, err)
	}
	if after, _ := w.client.Panes(t.Context()); len(after) != len(before) {
		t.Errorf("%d tabs, then %d", len(before), len(after))
	}

	w.key(slow, "ctrl+c")
	w.eventually("the shell", func() bool { return w.foreground(slow) == "bash" })
	if out, err := w.prx(lead, "open", "--background", otherID); err == nil {
		t.Errorf("opened a second tab after a minute at the shell: %s", out)
	}
	begin(3 * time.Minute)
	if out, err := w.prx(lead, "open", "--background", otherID); err != nil || !strings.Contains(out, "opened ") {
		t.Errorf("after a failed start: %s, %v", out, err)
	}
}
