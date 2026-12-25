package napper

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/vatsalpatel/paperrex/internal/agent"
	"github.com/vatsalpatel/paperrex/internal/claude"
	"github.com/vatsalpatel/paperrex/internal/config"
	"github.com/vatsalpatel/paperrex/internal/doctor/trustrule"
	"github.com/vatsalpatel/paperrex/internal/proc"
	"github.com/vatsalpatel/paperrex/internal/rex"
	"github.com/vatsalpatel/paperrex/internal/state"
)

// world is a throwaway Rex server with a fake claude. Nothing in it can reach
// the user's own servers: the runner refuses any other endpoint.
type world struct {
	// path goes in front of the server's own PATH.
	path      string
	t         *testing.T
	dir       string
	endpoint  string
	server    *exec.Cmd
	run       rex.Runner
	client    *rex.Client
	napper    *Napper
	sessionID string
}

// slots keeps parallel tests from starting too many servers at once.
var slots = make(chan struct{}, 6)

var binaries = sync.OnceValues(func() (string, error) {
	dir, err := os.MkdirTemp("", "prx-bin")
	if err != nil {
		return "", err
	}
	for name, pkg := range map[string]string{"claude": "./testdata/fakeclaude", "prx": "../../cmd/prx"} {
		if out, err := exec.Command("go", "build", "-ldflags", "-X main.onlyUnder="+scratchHomes, "-o", filepath.Join(dir, name), pkg).CombinedOutput(); err != nil {
			return "", errors.New(err.Error() + "\n" + string(out))
		}
	}
	return dir, nil
})

// scratchHomes is where newWorld puts its home folders, symlinks followed.
const scratchHomes = "/private/tmp/prx"

func TestMain(m *testing.M) {
	code := m.Run()
	if dir, err := binaries(); err == nil {
		os.RemoveAll(dir)
	}
	os.Exit(code)
}

func newWorld(t *testing.T) *world {
	if testing.Short() {
		t.Skip("needs a Rex server")
	}
	bin, err := exec.LookPath("rex")
	if err != nil {
		t.Skip("rex isn't installed")
	}
	t.Parallel()
	slots <- struct{}{}
	t.Cleanup(func() { <-slots })
	// Socket paths have a length limit that t.TempDir goes over on macOS.
	dir, err := os.MkdirTemp("/tmp", "prx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		t.Fatal(err)
	}
	// With its completions folder in place, fish doesn't fill it in the
	// background and outlive the cleanup.
	completions := "home/.local/share/fish/generated_completions"
	for _, d := range []string{"bin", "home", "project", "claude/sessions", completions} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	built, err := binaries()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"claude", "prx"} {
		if err := os.Link(filepath.Join(built, name), filepath.Join(dir, "bin", name)); err != nil {
			data, readErr := os.ReadFile(filepath.Join(built, name))
			if err := errors.Join(readErr, os.WriteFile(filepath.Join(dir, "bin", name), data, 0o755)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Symlink(bin, filepath.Join(dir, "bin", "rex")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "init.lua"), []byte(trustrule.Line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// The default socket for this HOME, so that prx finds the scratch server by
	// itself when it runs in one of its panes.
	socketDir := filepath.Join(dir, "home", "Library", "Application Support", "rex")
	if err := os.MkdirAll(socketDir, 0o700); err != nil {
		t.Fatal(err)
	}
	socket := url.URL{Scheme: "unix", Path: socketDir + "/server.sock"}
	w := &world{t: t, dir: dir, endpoint: socket.String()}
	cli := rex.CLI(bin)
	w.run = func(ctx context.Context, args ...string) ([]byte, error) {
		if len(args) < 2 || args[0] != "-S" || args[1] != w.endpoint {
			return nil, errors.New("test tried to leave the scratch server: " + strings.Join(args, " "))
		}
		return cli(ctx, args...)
	}
	w.client = rex.NewClient(w.run, rex.Server{Label: rex.LocalLabel, Endpoint: w.endpoint})
	cfg := config.Default()
	cfg.Nap.AfterMinutes = 0
	w.napper = &Napper{
		Adapters:   []agent.Adapter{claude.New(filepath.Join(dir, "home"))},
		Config:     cfg,
		Store:      state.NewStore(filepath.Join(dir, "state", "paperrex")),
		Executable: filepath.Join(dir, "bin", "prx"),
		Processes:  proc.Snapshot,
	}
	w.startServer(bin)
	t.Cleanup(w.stopServer)
	if found := w.localEndpoint(bin); found != w.endpoint {
		t.Fatalf("prx in a scratch pane would use %s, not %s", found, w.endpoint)
	}
	// The first tab keeps the focus, so that the others may nap.
	w.sessionID = w.rexJSON("new", "test", "--json", "--shell=none", "--", "/bin/bash", "--noprofile", "--norc")["session_id"].(string)
	return w
}

func (w *world) env() []string {
	return []string{"HOME=" + w.dir + "/home", "PATH=" + w.path + "/usr/bin:/bin", "SHELL=/bin/bash", "USER=" + os.Getenv("USER"), "TERM=xterm-256color"}
}

func (w *world) localEndpoint(bin string) string {
	w.t.Helper()
	cmd := exec.Command(bin, "--autostart=false", "hosts", "list", "--json")
	cmd.Env = w.env()
	out, err := cmd.Output()
	if err != nil {
		w.t.Fatal(err)
	}
	var hosts struct {
		Home  struct{ Endpoint string }
		Hosts []any
	}
	if err := json.Unmarshal(out, &hosts); err != nil {
		w.t.Fatal(err)
	}
	if len(hosts.Hosts) > 0 {
		w.t.Fatalf("a scratch pane can see other hosts: %s", out)
	}
	return hosts.Home.Endpoint
}

func (w *world) startServer(bin string) {
	w.t.Helper()
	w.server = exec.Command(bin, "server", "run", "--listen", w.endpoint, "--state-dir", w.dir+"/rexstate", "--config", w.dir+"/init.lua", "--no-fs")
	w.server.Env = w.env()
	if err := w.server.Start(); err != nil {
		w.t.Fatal(err)
	}
	w.eventually("the server answers", func() bool {
		_, err := w.client.Panes(w.t.Context())
		return err == nil
	})
}

func (w *world) stopServer() {
	w.server.Process.Signal(syscall.SIGTERM)
	w.server.Wait()
}

func (w *world) rexJSON(args ...string) map[string]any {
	w.t.Helper()
	out, err := w.run(context.Background(), append([]string{"-S", w.endpoint}, args...)...)
	if err != nil {
		w.t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(out, &v); err != nil {
		w.t.Fatal(err)
	}
	return v
}

// open starts a fake Claude from a shell in a new tab.
func (w *world) open(tab, id, command string, env ...string) string {
	w.t.Helper()
	w.transcript(id, "Reply in "+tab+".")
	block := w.shell(tab, append([]string{"FAKE_ID=" + id}, env...)...)
	w.typeLine(block, command)
	w.eventually("claude in "+tab, func() bool {
		return w.foreground(block) == "claude" && strings.Contains(w.screen(block), "status line")
	})
	return block
}

func (w *world) transcript(id, reply string) {
	w.t.Helper()
	project := w.dir + "/project"
	dashed := strings.NewReplacer("/", "-", "_", "-", ".", "-").Replace(project)
	path := filepath.Join(w.dir, "claude", "projects", dashed, id+".jsonl")
	data := `{"type":"user","cwd":"` + project + `","message":{"content":"Hello"}}` + "\n" +
		`{"type":"assistant","message":{"content":[{"type":"text","text":"` + reply + `"}]}}` + "\n"
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(data), 0o600)); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) typeLine(block, line string) {
	w.t.Helper()
	if err := TypeLine(w.t.Context(), w.client, w.pane(block), line); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) shell(tab string, env ...string) string {
	w.t.Helper()
	args := []string{"window", "new", "-s", w.sessionID, tab, "-c", w.dir + "/project", "--focus=false", "--json", "--shell=none"}
	for _, e := range append([]string{
		"PATH=" + w.dir + "/bin:/usr/bin:/bin", "HOME=" + w.dir + "/home", "XDG_STATE_HOME=" + w.dir + "/state",
		"XDG_CONFIG_HOME=" + w.dir + "/config", "CLAUDE_CONFIG_DIR=" + w.dir + "/claude",
	}, env...) {
		args = append(args, "--env", e)
	}
	created := w.rexJSON(append(args, "--", "/bin/bash", "--noprofile", "--norc")...)
	block := created["block_ids"].([]any)[0].(string)
	w.eventually("a shell in "+tab, func() bool { return w.foreground(block) == "bash" })
	return block
}

func (w *world) pane(block string) rex.Pane {
	w.t.Helper()
	panes, err := w.client.Panes(w.t.Context())
	if err != nil {
		w.t.Fatal(err)
	}
	i := slices.IndexFunc(panes, func(p rex.Pane) bool { return p.BlockID == block })
	if i < 0 {
		w.t.Fatal("no pane " + block)
	}
	return panes[i]
}

func (w *world) foreground(block string) string {
	p, err := w.client.Processes(w.t.Context(), w.pane(block))
	if err != nil || p.Foreground == nil {
		return ""
	}
	return p.Foreground.Name
}

func (w *world) screen(block string) string {
	p := w.pane(block)
	out, _ := w.run(w.t.Context(), "-S", w.endpoint, "capture", "-s", p.SessionID, "-b", p.BlockID, "--trim")
	return string(out)
}

func (w *world) key(block, key string) {
	w.t.Helper()
	if err := w.client.Key(w.t.Context(), w.pane(block), key); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) eventually(what string, ok func() bool) {
	w.t.Helper()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		if ok() {
			return
		}
	}
	w.t.Fatal("waited too long for " + what)
}

func (w *world) tab(block string) Tab {
	w.t.Helper()
	scan, err := w.napper.Scan(w.t.Context(), []*rex.Client{w.client})
	if err != nil {
		w.t.Fatal(err)
	}
	i := slices.IndexFunc(scan.Tabs, func(t Tab) bool { return t.Pane.BlockID == block })
	if i < 0 {
		w.t.Fatalf("no agent in %s, warnings: %v", block, scan.Warnings)
	}
	return scan.Tabs[i]
}

func (w *world) nap(block string) state.Nap {
	w.t.Helper()
	tab := w.tab(block)
	if !tab.MayNap() {
		w.t.Fatalf("may not nap: %q, draft %q", tab.Reasons, tab.Facts.Draft)
	}
	nap, err := w.napper.Nap(w.t.Context(), tab)
	if err != nil {
		w.t.Fatal(err)
	}
	return nap
}

func (w *world) awakeWith(block, id string) {
	w.t.Helper()
	w.eventually("claude to come back", func() bool {
		return w.foreground(block) == "claude" && strings.Contains(w.screen(block), "fake claude "+id)
	})
}

func TestNapAndWake(t *testing.T) {
	w := newWorld(t)
	block := w.open("infra", demoID, "claude --model opus")
	nap := w.nap(block)

	if want := []string{"claude", "--resume", demoID, "--model", "opus"}; !slices.Equal(nap.Command, want) {
		t.Errorf("command = %q, want %q", nap.Command, want)
	}
	if nap.LastReply != "Reply in infra." || nap.FreedBytes == 0 || nap.CWD != w.dir+"/project" {
		t.Errorf("nap = %+v", nap)
	}
	w.eventually("the sleeping screen", func() bool {
		s := w.screen(block)
		return strings.Contains(s, "infra") && strings.Contains(s, "Reply in infra.") && strings.Contains(s, "enter wake")
	})
	if asleep, err := Sleeping(t.Context(), w.client, w.pane(block)); err != nil || !asleep {
		t.Errorf("Sleeping = %v %v", asleep, err)
	}

	w.key(block, "enter")
	w.awakeWith(block, demoID)
	if tab := w.tab(block); tab.conversationID != demoID || !slices.Equal(tab.resume.Command, nap.Command) {
		t.Errorf("woke as %q", tab.resume.Command)
	}
	if naps, _ := w.napper.Store.List(); len(naps) != 0 {
		t.Errorf("records left behind: %+v", naps)
	}
}

func TestShellKeepsTheNapAndQuitForgetsIt(t *testing.T) {
	w := newWorld(t)
	block := w.open("infra", demoID, "claude")
	w.nap(block)
	w.key(block, "s")
	w.eventually("the shell", func() bool { return w.foreground(block) == "bash" })
	if naps, _ := w.napper.Store.List(); len(naps) != 1 {
		t.Fatalf("records = %+v", naps)
	}
	w.typeLine(block, "prx wake")
	w.awakeWith(block, demoID)

	w.nap(block)
	w.key(block, "q")
	w.eventually("the shell", func() bool { return w.foreground(block) == "bash" })
	if naps, _ := w.napper.Store.List(); len(naps) != 0 {
		t.Errorf("records = %+v", naps)
	}
}

func TestNeverNapped(t *testing.T) {
	w := newWorld(t)
	for i, tc := range []struct{ tab, env, want string }{
		{"blocked", "FAKE_STATE=blocked", "blocked"},
		{"working", "FAKE_STATE=working", "working"},
		{"job", "FAKE_JOB=1", "running sleep"},
		{"draft", "FAKE_DRAFT=half a thought", "unsent draft"},
	} {
		id := strings.Replace(demoID, "1", string(rune('2'+i)), 1)
		block := w.open(tc.tab, id, "claude", tc.env)
		tab := w.tab(block)
		if !strings.Contains(strings.Join(tab.Reasons, "; "), tc.want) {
			t.Errorf("%s: reasons = %q", tc.tab, tab.Reasons)
		}
		tab.Reasons = nil
		_, err := w.napper.Nap(t.Context(), tab)
		if _, ok := errors.AsType[ineligible](err); !ok {
			t.Errorf("%s: err = %v, want one that lets the daemon try again", tc.tab, err)
		}
		if w.foreground(block) != "claude" || strings.Contains(w.screen(block), "/exit") {
			t.Errorf("%s: the pane was touched", tc.tab)
		}
	}
}

func TestStubbornAgentIsLeftAlone(t *testing.T) {
	w := newWorld(t)
	block := w.open("stubborn", demoID, "claude", "FAKE_STUBBORN=1")
	_, err := w.napper.Nap(t.Context(), w.tab(block))
	if _, ok := errors.AsType[ineligible](err); err == nil || ok {
		t.Fatalf("err = %v, want one that makes the daemon give up", err)
	}
	if w.foreground(block) != "claude" {
		t.Error("claude is gone")
	}
	if _, ok := errors.AsType[refused](err); !ok {
		t.Errorf("err = %v, so the daemon would keep trying", err)
	}
	// It got /exit, so it could still quit and need its record.
	if naps, _ := w.napper.Store.List(); len(naps) != 1 {
		t.Errorf("records = %+v", naps)
	}
	scan, err := w.napper.Scan(t.Context(), []*rex.Client{w.client})
	if err != nil {
		t.Fatal(err)
	}
	(&Daemon{Napper: w.napper}).forgetWoken(scan)
	if naps, _ := w.napper.Store.List(); len(naps) != 0 {
		t.Errorf("records of a running agent = %+v", naps)
	}
}

func TestWakeSaysWhenItDoesnt(t *testing.T) {
	w := newWorld(t)
	target := w.open("infra", demoID, "claude")
	nap := w.nap(target)
	block := w.shell("other")
	if err := w.napper.Store.Update(nap.ID, func(n *state.Nap) { n.CWD = "/nowhere" }); err != nil {
		t.Fatal(err)
	}
	// The sleeping screen read its record when it started.
	w.key(target, "s")
	w.eventually("the shell", func() bool { return w.foreground(target) == "bash" })
	w.typeLine(target, "clear; prx sleep "+nap.ID)
	w.eventually("the sleeping screen", func() bool { return w.foreground(target) == "prx" && strings.Contains(w.screen(target), "enter wake") })
	w.typeLine(block, "prx wake infra")
	w.eventually("the failure", func() bool { return strings.Contains(w.screen(block), "it didn't wake") })
}

func TestWakeHereWontStartASecondCopy(t *testing.T) {
	w := newWorld(t)
	first := w.open("infra", demoID, "claude")
	w.nap(first)
	w.key(first, "s")
	w.eventually("the shell", func() bool { return w.foreground(first) == "bash" })
	w.open("copy", demoID, "claude")
	w.typeLine(first, "prx wake")
	w.eventually("the refusal", func() bool { return strings.Contains(w.screen(first), "running already, in local/test/copy") })
}

func TestNewTabKeepsTheEnvironment(t *testing.T) {
	w := newWorld(t)
	target := w.open("infra", demoID, "claude")
	if nap := w.nap(target); !slices.Contains(nap.Env, "CLAUDE_CONFIG_DIR="+w.dir+"/claude") {
		t.Fatalf("env %v", nap.Env)
	}
	if err := w.client.ClosePane(t.Context(), w.pane(target)); err != nil {
		t.Fatal(err)
	}
	block := w.shell("search")
	w.typeLine(block, "prx r")
	w.eventually("the list", func() bool { return strings.Contains(w.screen(block), "closed tab") })
	before, _ := w.client.Panes(t.Context())
	w.key(block, "ctrl+t")
	w.eventually("the new tab's command", func() bool {
		now, _ := w.client.Panes(t.Context())
		if len(now) != len(before)+1 {
			return false
		}
		screen := strings.ReplaceAll(w.screen(now[len(now)-1].BlockID), "\n", "")
		return strings.Contains(screen, "CLAUDE_CONFIG_DIR=")
	})
}

func TestUnnamedTabsUseTheirTitle(t *testing.T) {
	w := newWorld(t)
	created := w.rexJSON("window", "new", "-s", w.sessionID, "--focus=false", "--json", "--shell=none", "--", "/bin/bash", "--noprofile", "--norc")
	block := created["block_ids"].([]any)[0].(string)
	w.eventually("a shell", func() bool { return w.foreground(block) == "bash" })
	if p := w.pane(block); !strings.HasPrefix(p.Tab, "Window ") {
		t.Fatalf("tab %q before it has a title", p.Tab)
	}
	w.typeLine(block, `printf '\033]2;plumbing notes\007'`)
	w.eventually("the title", func() bool { return w.pane(block).Tab == "plumbing notes" })
	if p := w.pane(block); !strings.HasPrefix(p.Label, "Window ") {
		t.Errorf("label %q", p.Label)
	}

	named := w.open("infra", demoID, "claude")
	w.nap(named)
	w.eventually("the sleeping tab's title", func() bool {
		p := w.pane(named)
		out, _ := w.run(t.Context(), "-S", w.endpoint, "block", "call", "-s", p.SessionID, "-b", p.BlockID, "title")
		return strings.Contains(string(out), `"infra"`)
	})
}

func TestSleepSurvivesServerRestart(t *testing.T) {
	w := newWorld(t)
	block := w.open("infra", demoID, "claude")
	w.nap(block)
	w.eventually("the resume record", func() bool {
		records, err := w.client.ResumeRecords(t.Context(), w.pane(block))
		return err == nil && slices.ContainsFunc(records, func(r rex.ResumeRecord) bool {
			return r.Trusted && r.Command[0] == "prx"
		})
	})

	bin := w.server.Path
	w.stopServer()
	w.startServer(bin)

	w.eventually("the sleeping screen after a restart", func() bool {
		asleep, err := Sleeping(t.Context(), w.client, w.pane(block))
		return err == nil && asleep && strings.Contains(w.screen(block), "enter wake")
	})
	w.key(block, "w")
	w.awakeWith(block, demoID)
}

func (w *world) focus(block, action string) {
	w.t.Helper()
	event, _ := json.Marshal(map[string]any{
		"session_id": w.sessionID, "block_id": block,
		"event": map[string]any{"type": "focus", "payload": map[string]string{"action": action}},
	})
	if _, err := w.run(w.t.Context(), "-S", w.endpoint, "api", "call", "block.event", string(event)); err != nil {
		w.t.Fatal(err)
	}
}

func TestAutoWake(t *testing.T) {
	w := newWorld(t)
	w.writeConfig("wake: {mode: auto}")
	block := w.open("infra", demoID, "claude")
	w.nap(block)
	w.eventually("the sleeping screen", func() bool { return strings.Contains(w.screen(block), "enter wake") })

	w.focus(block, "in")
	w.focus(block, "out")
	time.Sleep(time.Second)
	if w.foreground(block) != "prx" {
		t.Fatal("flicking past the tab woke it")
	}
	w.focus(block, "in")
	w.awakeWith(block, demoID)
}

func TestPickerResumesClosedConversation(t *testing.T) {
	w := newWorld(t)
	w.transcript(otherID, "The walrus report is finished.")
	w.transcript(demoID, "Something else.")
	block := w.shell("search")
	w.typeLine(block, "prx r")
	w.eventually("the list", func() bool { return strings.Contains(w.screen(block), "2 of 2") })
	if err := w.client.Send(t.Context(), w.pane(block), "walrus"); err != nil {
		t.Fatal(err)
	}
	w.eventually("the match", func() bool { return strings.Contains(w.screen(block), "1 of 2") })
	w.key(block, "enter")
	w.awakeWith(block, otherID)
}

func TestPickerOpensNewTabThatCanNap(t *testing.T) {
	w := newWorld(t)
	w.transcript(otherID, "The walrus report is finished.")
	block := w.shell("search")
	// The new tab gets its shell from the server, so it needs the fake claude on
	// that shell's PATH. This test only looks at what gets typed there.
	w.typeLine(block, "prx r")
	w.eventually("the list", func() bool {
		s := w.screen(block)
		return strings.Contains(s, "1 of 1") && !strings.Contains(s, "looking for")
	})
	before, _ := w.client.Panes(t.Context())
	w.key(block, "ctrl+t")
	w.eventually("a new tab", func() bool {
		now, _ := w.client.Panes(t.Context())
		if len(now) != len(before)+1 {
			return false
		}
		return strings.Contains(w.screen(now[len(now)-1].BlockID), "claude --resume "+otherID)
	})
}

func TestPickerJumpsToOpenAndSleepingTabs(t *testing.T) {
	w := newWorld(t)
	open := w.open("running", demoID, "claude")
	asleep := w.open("sleepy", otherID, "claude")
	w.nap(asleep)
	w.writeConfig("servers: [elsewhere]")
	block := w.shell("search")
	for _, tc := range []struct{ query, target, id string }{{"running", open, demoID}, {"sleepy", asleep, otherID}} {
		w.typeLine(block, "prx r")
		w.eventually("the list", func() bool { return strings.Contains(w.screen(block), "2 of 2") })
		if err := w.client.Send(t.Context(), w.pane(block), tc.query); err != nil {
			t.Fatal(err)
		}
		w.eventually("the match", func() bool { return strings.Contains(w.screen(block), "1 of 2") })
		w.key(block, "enter")
		w.eventually("the jump", func() bool { return w.pane(tc.target).Focused })
		w.awakeWith(tc.target, tc.id)
		w.eventually("the shell", func() bool { return w.foreground(block) == "bash" })
	}
	history, err := w.napper.Store.History()
	if err != nil || len(history) < 1 {
		t.Errorf("history = %v, %v", history, err)
	}
}

func TestWakeByName(t *testing.T) {
	w := newWorld(t)
	target := w.open("infra", demoID, "claude")
	w.nap(target)
	block := w.shell("other")
	w.typeLine(block, "prx wake infra")
	w.awakeWith(target, demoID)
}

func TestConnectionAnswersLikeTheCLI(t *testing.T) {
	w := newWorld(t)
	block := w.open("infra", demoID, "claude")
	look := func() string {
		panes, err := w.client.Panes(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		pane := w.pane(block)
		processes, err1 := w.client.Processes(t.Context(), pane)
		status, err2 := w.client.Status(t.Context(), pane)
		resume, err3 := w.client.ResumeRecords(t.Context(), pane)
		screen, err4 := w.client.Screen(t.Context(), pane)
		if err := errors.Join(err1, err2, err3, err4); err != nil {
			t.Fatal(err)
		}
		all, _ := json.MarshalIndent([]any{panes, processes, status, resume, strings.TrimSpace(screen)}, "", " ")
		return string(all)
	}
	cli := look()
	w.client.Connect(t.Context())
	defer w.client.Close()
	if !w.client.Connected() {
		t.Fatal("no connection")
	}
	if over := look(); over != cli {
		t.Errorf("CLI:\n%s\nconnection:\n%s", cli, over)
	}
}

func TestNapNowSkipsOnlyTheWait(t *testing.T) {
	w := newWorld(t)
	w.napper.Config.Nap.AfterMinutes = 60
	block := w.open("infra", demoID, "claude")
	tab := w.tab(block)
	if tab.MayNap() || len(tab.Blockers(w.napper.Config)) != 0 {
		t.Errorf("reasons %q, blockers %q", tab.Reasons, tab.Blockers(w.napper.Config))
	}
	if err := w.napper.Store.Pin(block, true); err != nil {
		t.Fatal(err)
	}
	if _, err := w.napper.NapNow(t.Context(), tab); err == nil {
		t.Fatal("napped a pinned tab")
	}
	if err := w.napper.Store.Pin(block, false); err != nil {
		t.Fatal(err)
	}
	w.key(block, "x")
	w.eventually("the draft", func() bool { return strings.Contains(w.screen(block), "\u00a0x") })
	if _, err := w.napper.NapNow(t.Context(), tab); err == nil {
		t.Fatal("napped a tab with a draft")
	}
	w.key(block, "enter")
	w.eventually("an empty box", func() bool { return strings.Contains(w.screen(block), "Try") })
	if _, err := w.napper.NapNow(t.Context(), tab); err != nil {
		t.Fatal(err)
	}
}

func TestInterruptedNapFinishes(t *testing.T) {
	w := newWorld(t)
	block := w.open("infra", demoID, "claude")
	tab := w.tab(block)
	ctx, cancel := context.WithCancel(t.Context())
	go func() {
		for {
			if naps, _ := w.napper.Store.List(); len(naps) > 0 {
				cancel()
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
	}()
	if _, err := w.napper.Nap(ctx, tab); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() == nil {
		t.Fatal("never interrupted")
	}
	if asleep, err := Sleeping(t.Context(), w.client, w.pane(block)); err != nil || !asleep {
		t.Errorf("Sleeping = %v %v", asleep, err)
	}
}

func TestDashboardNapsPinsAndWakes(t *testing.T) {
	w := newWorld(t)
	target := w.open("infra", demoID, "claude")
	top := w.shell("top")
	w.typeLine(top, "prx top")
	shows := func(what string) {
		t.Helper()
		w.eventually(what, func() bool { return strings.Contains(w.screen(top), what) })
	}
	shows("local/test/infra")
	shows("isn't running")

	w.key(top, "k")
	shows("kept awake")
	w.key(top, "n")
	shows("didn't nap")
	if w.foreground(target) != "claude" {
		t.Fatal("napped a pinned tab")
	}
	w.key(top, "k")
	shows("it may nap again")
	w.key(top, "n")
	w.key(top, "q")
	w.eventually("the dashboard to close", func() bool { return w.foreground(top) == "bash" })
	if asleep, err := Sleeping(t.Context(), w.client, w.pane(target)); err != nil || !asleep {
		t.Fatalf("closing the dashboard cut the nap off: %v %v", asleep, err)
	}

	w.typeLine(top, "clear; prx top")
	shows("ASLEEP")
	w.key(top, "enter")
	w.eventually("the jump", func() bool { return w.pane(target).Focused })
	w.key(top, "w")
	w.awakeWith(target, demoID)
	shows("IDLE")
}

func TestDashboardSearchOpensConversations(t *testing.T) {
	w := newWorld(t)
	w.writeConfig("servers: [elsewhere]")
	w.transcript(otherID, "The walrus report is finished.")
	sleepy := w.open("sleepy", demoID, "claude")
	w.nap(sleepy)
	top := w.shell("top")
	w.typeLine(top, "prx top")
	shows := func(what string) {
		t.Helper()
		w.eventually(what, func() bool { return strings.Contains(w.screen(top), what) })
	}
	find := func(query string) {
		t.Helper()
		w.key(top, "/")
		shows("2 of 2 conversations")
		if err := w.client.Send(t.Context(), w.pane(top), query); err != nil {
			t.Fatal(err)
		}
		shows("/ " + query)
	}
	shows("local/test/sleepy")

	before, _ := w.client.Panes(t.Context())
	find("walrus")
	shows("1 of 2 conversations")
	w.key(top, "enter")
	var made rex.Pane
	w.eventually("a new tab", func() bool {
		now, _ := w.client.Panes(t.Context())
		if len(now) != len(before)+1 {
			return false
		}
		made = now[len(now)-1]
		return strings.Contains(w.screen(made.BlockID), "claude --resume "+otherID)
	})
	if !made.Focused {
		t.Error("the new tab didn't get the focus")
	}
	shows("leaves out local")

	find("walrus")
	w.key(top, "enter")
	shows("just opened")
	if now, _ := w.client.Panes(t.Context()); len(now) != len(before)+1 {
		t.Error("opened a second copy")
	}

	find("sleepy")
	w.key(top, "enter")
	w.awakeWith(sleepy, demoID)
	w.eventually("the jump", func() bool { return w.pane(sleepy).Focused })
	if w.foreground(top) != "prx" {
		t.Error("the dashboard closed")
	}
}

func TestDashboardPeeksAndCloses(t *testing.T) {
	w := newWorld(t)
	sleepy := w.open("sleepy", demoID, "claude")
	w.nap(sleepy)
	awake := w.open("infra", otherID, "claude")
	top := w.shell("top")
	w.typeLine(top, "prx top")
	shows := func(what string) {
		t.Helper()
		w.eventually(what, func() bool { return strings.Contains(w.screen(top), what) })
	}
	gone := func(block string) bool {
		panes, err := w.client.Panes(t.Context())
		return err == nil && !slices.ContainsFunc(panes, func(p rex.Pane) bool { return p.BlockID == block })
	}
	shows("local/test/sleepy")
	if w.napper.Store.FreedSince(time.Now().Add(-time.Hour)) == 0 {
		t.Error("the nap isn't in the total")
	}

	w.key(top, "k")
	shows("kept awake")
	w.key(top, "p")
	shows("Reply in infra.")
	w.key(top, "escape")
	shows("IDLE")
	w.key(top, "x")
	shows("close local/test/infra?")
	w.key(top, "n")
	shows("kept local/test/infra")
	if gone(awake) {
		t.Fatal("closed without a yes")
	}
	w.key(top, "x")
	shows("y close")
	w.key(top, "y")
	w.eventually("infra to close", func() bool { return gone(awake) })
	shows("closed infra")
	if pins, err := w.napper.Store.Pins(); err != nil || len(pins) != 0 {
		t.Errorf("pins %v, %v after closing", pins, err)
	}

	w.key(top, "p")
	shows("Reply in sleepy.")
	w.key(top, "escape")
	shows("ASLEEP")
	w.key(top, "x")
	shows("close local/test/sleepy?")
	w.key(top, "y")
	w.eventually("sleepy to close", func() bool { return gone(sleepy) })
	if naps, _ := w.napper.Store.List(); len(naps) != 1 {
		t.Errorf("%d nap records, want the one that keeps its flags", len(naps))
	}
	w.key(top, "/")
	shows("2 of 2 conversations")
	shows("closed tab")
}

// The scratch server starts without any rule, like a new install.
func TestSetup(t *testing.T) {
	w := newWorld(t)
	bin := w.server.Path
	w.stopServer()
	w.path = w.dir + "/bin:"
	lua := w.dir + "/init.lua"
	home := w.dir + "/home/.config/rex"
	if err := errors.Join(os.WriteFile(lua, []byte("-- mine"), 0o600), os.MkdirAll(home, 0o700), os.Symlink(lua, home+"/init.lua")); err != nil {
		t.Fatal(err)
	}
	w.startServer(bin)
	block := w.shell("setup")
	shows := func(what string) {
		t.Helper()
		w.eventually(what, func() bool { return strings.Contains(w.screen(block), what) })
	}
	w.typeLine(block, "unset XDG_CONFIG_HOME XDG_STATE_HOME; prx setup")
	shows("reload Rex's config? [y/N]")
	w.typeLine(block, "n")
	shows("Left it as it is.")
	shows("Add a skill to")
	w.typeLine(block, "n")
	shows("No skill added.")
	shows("Start the daemon in a new tab?")
	w.typeLine(block, "n")
	shows("prx daemon --dry-run only shows")
	if data, _ := os.ReadFile(lua); string(data) != "-- mine" {
		t.Fatalf("changed init.lua after a no: %s", data)
	}

	w.typeLine(block, "clear; prx setup")
	shows("reload Rex's config? [y/N]")
	w.typeLine(block, "y")
	shows("Reloaded local.")
	shows("Add a skill to")
	w.typeLine(block, "y")
	shows("Added the skill.")
	if data, err := os.ReadFile(w.dir + "/claude/skills/prx/SKILL.md"); err != nil || !strings.Contains(string(data), "prx skill") {
		t.Fatalf("skill: %s, %v", data, err)
	}
	w.typeLine(block, "y")
	shows("The daemon runs in the tab called prx.")
	data, _ := os.ReadFile(lua)
	if s := string(data); !strings.HasPrefix(s, "-- mine\n") || !strings.Contains(s, trustrule.Line) || !strings.Contains(s, trustrule.Start) {
		t.Fatalf("init.lua: %s", s)
	}
	daemon := func() (rex.Pane, bool) {
		panes, err := w.client.Panes(t.Context())
		if err != nil {
			return rex.Pane{}, false
		}
		i := slices.IndexFunc(panes, func(p rex.Pane) bool { return p.Tab == "prx" })
		if i < 0 {
			return rex.Pane{}, false
		}
		return panes[i], strings.Contains(w.screen(panes[i].BlockID), "checking every")
	}
	running := func() bool { _, ok := daemon(); return ok }
	w.eventually("the daemon", running)
	first, _ := daemon()
	if first.Focused {
		t.Error("the daemon's tab took the focus")
	}
	w.eventually("the daemon's resume record", func() bool {
		records, err := w.client.ResumeRecords(t.Context(), first)
		return err == nil && slices.ContainsFunc(records, func(r rex.ResumeRecord) bool { return r.Trusted && r.Command[0] == "prx" })
	})

	w.typeLine(block, "clear; prx setup")
	shows("Rex already trusts prx.")
	shows("already has the prx skill")
	shows("running already")
}

// The tab has its own environment, which Rex keeps. A tab without one comes back
// through the user's login shell, with the real home folder.
func TestDaemonSurvivesServerRestart(t *testing.T) {
	w := newWorld(t)
	bin := w.server.Path
	w.stopServer()
	if err := os.WriteFile(w.dir+"/init.lua", []byte(trustrule.Start+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.startServer(bin)
	block := w.shell("daemon")
	w.typeLine(block, "prx daemon")
	w.eventually("the resume record", func() bool {
		records, err := w.client.ResumeRecords(t.Context(), w.pane(block))
		return err == nil && slices.ContainsFunc(records, func(r rex.ResumeRecord) bool { return r.Trusted && r.Command[0] == "prx" })
	})
	pid := func() int {
		p, err := w.client.Processes(t.Context(), w.pane(block))
		if err != nil || p.Foreground == nil || p.Foreground.Name != "prx" {
			return 0
		}
		return p.Foreground.PID
	}
	before := pid()
	w.stopServer()
	w.startServer(bin)
	w.eventually("the daemon after a restart", func() bool {
		return pid() != 0 && pid() != before && w.napper.Store.DaemonRunning()
	})
}

func (w *world) writeConfig(yaml string) {
	w.t.Helper()
	file := filepath.Join(w.dir, "config", "paperrex", "config.yaml")
	if err := errors.Join(os.MkdirAll(filepath.Dir(file), 0o700), os.WriteFile(file, []byte(yaml+"\n"), 0o600)); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) exists(name string) bool {
	_, err := os.Stat(filepath.Join(w.dir, name))
	return err == nil
}

func (w *world) read(name string) string {
	w.t.Helper()
	data, err := os.ReadFile(filepath.Join(w.dir, name))
	if err != nil {
		w.t.Fatal(err)
	}
	return string(data)
}

func TestScheduledTaskSurvives(t *testing.T) {
	w := newWorld(t)
	block := w.open("plants", demoID, "claude", "FAKE_TASK=water the plants")
	_, err := w.napper.Nap(t.Context(), w.tab(block))
	if _, ok := errors.AsType[refused](err); !ok || !strings.Contains(err.Error(), "scheduled task · water the plants") {
		t.Fatalf("err = %v", err)
	}
	if s := w.screen(block); strings.Contains(s, "Exit and stop") || !strings.Contains(s, "status line") {
		t.Errorf("the question is still open:\n%s", s)
	}
	w.key(block, "enter")
	time.Sleep(300 * time.Millisecond)
	if w.foreground(block) != "claude" {
		t.Error("claude is gone")
	}
	if naps, _ := w.napper.Store.List(); len(naps) != 0 {
		t.Errorf("records = %+v", naps)
	}

	tab := w.tab(block)
	if f := (failure{tab.Program.PID, time.Now()}); !f.holds(tab) {
		t.Error("the daemon would ask again right away")
	}
	if f := (failure{tab.Program.PID, tab.Facts.IdleSince().Add(-time.Second)}); f.holds(tab) {
		t.Error("the daemon would never try again")
	}
}

// A new user has none of these folders.
func TestSetupOnACleanHome(t *testing.T) {
	w := newWorld(t)
	block := w.shell("setup")
	w.typeLine(block, "unset XDG_CONFIG_HOME XDG_STATE_HOME CLAUDE_CONFIG_DIR; prx setup")
	answer := func(question, reply string) {
		t.Helper()
		w.eventually(question, func() bool { return strings.Contains(w.screen(block), question) })
		w.typeLine(block, reply)
	}
	answer("reload Rex's config? [y/N]", "y")
	answer("Add a skill to", "y")
	w.eventually("the skill", func() bool { return strings.Contains(w.screen(block), "Added the skill.") })
	for _, file := range []string{"/home/.config/rex/init.lua", "/home/.claude/skills/prx/SKILL.md"} {
		if !w.exists(file[1:]) {
			t.Error("no " + file)
		}
	}
}
