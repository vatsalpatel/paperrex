package claude

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vatsalpatel/paperrex/internal/agent"
	"github.com/vatsalpatel/paperrex/internal/proc"
)

const id = "11111111-2222-4333-8444-555555555555"

func setup(t *testing.T) (Adapter, string) {
	t.Helper()
	t.Setenv(configDirEnv, "")
	home := t.TempDir()
	return New(home), home
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMatches(t *testing.T) {
	for _, tc := range []struct {
		program agent.Program
		want    bool
	}{
		{agent.Program{Name: "2.1.357", Argv0: "claude"}, true},
		{agent.Program{Name: "node", Argv0: "node", Script: "/opt/bin/claude"}, true},
		{agent.Program{Name: "fish", Argv0: "-fish"}, false},
		{agent.Program{Name: "vim", Argv0: "vim"}, false},
	} {
		if got := (Adapter{}).Matches(tc.program); got != tc.want {
			t.Errorf("Matches(%+v) = %v", tc.program, got)
		}
	}
}

func TestConversationID(t *testing.T) {
	got, ok := Adapter{}.ConversationID([]string{"claude", "--resume", id, "--model", "opus"})
	if !ok || got != id {
		t.Errorf("got %q %v", got, ok)
	}
	for _, bad := range [][]string{nil, {"claude"}, {"claude", "--resume"}, {"claude", "--resume", "../x"}} {
		if _, ok := (Adapter{}).ConversationID(bad); ok {
			t.Errorf("accepted %v", bad)
		}
	}
}

func TestOwnRecord(t *testing.T) {
	a, home := setup(t)
	path := filepath.Join(home, ".claude", "sessions", "42.json")
	if _, ok := a.OwnRecord(42, nil); ok {
		t.Error("found a record in a missing folder")
	}
	write(t, path, `{"pid":42,"sessionId":"`+id+`","status":"idle","statusUpdatedAt":1798000000000,"somethingNew":{"a":1}}`)
	rec, ok := a.OwnRecord(42, nil)
	if !ok || !rec.Idle || rec.ConversationID != id || !rec.Since.Equal(time.UnixMilli(1798000000000)) {
		t.Errorf("got %+v %v", rec, ok)
	}
	write(t, path, `{"sessionId":"`+id+`","status":"shell"}`)
	if rec, ok := a.OwnRecord(42, nil); !ok || rec.Idle || !rec.Since.IsZero() {
		t.Errorf("shell status: %+v %v", rec, ok)
	}
	for _, bad := range []string{`{"status":"idle"}`, `{"sessionId":"x"}`, `{"sessionId":`, `[]`} {
		write(t, path, bad)
		if _, ok := a.OwnRecord(42, nil); ok {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestConfigDirFromEnv(t *testing.T) {
	a, _ := setup(t)
	other := t.TempDir()
	write(t, filepath.Join(other, "projects", "-somewhere", id+".jsonl"), "")
	if a.Saved(id, nil) {
		t.Error("found it without the variable")
	}
	if !a.Saved(id, []string{configDirEnv + "=" + other}) {
		t.Error("ignored " + configDirEnv)
	}
}

func TestLastReply(t *testing.T) {
	reply := func(text string) string {
		return `{"type":"assistant","isSidechain":false,"message":{"role":"assistant","content":[{"type":"text","text":"` + text + `"}]}}` + "\n"
	}
	tool := `{"type":"assistant","message":{"content":[{"type":"tool_use","name":"Bash"}]}}` + "\n"
	user := `{"type":"user","message":{"content":"thanks"}}` + "\n"
	sidechain := `{"type":"assistant","isSidechain":true,"message":{"content":[{"type":"text","text":"from a subagent"}]}}` + "\n"

	for name, tc := range map[string]struct{ transcript, want string }{
		"last one wins":        {reply("first") + reply("second") + user, "second"},
		"skips tool calls":     {reply("text") + tool, "text"},
		"skips subagents":      {reply("main") + sidechain, "main"},
		"cut off mid-line":     {reply("whole") + `{"type":"assistant","message":{"content":[{"type":"te`, "whole"},
		"string content":       {`{"type":"assistant","message":{"content":"plain"}}`, "plain"},
		"unknown block":        {reply("known") + `{"type":"assistant","message":{"content":[{"type":"hologram"}]}}`, "known"},
		"content changed type": {reply("known") + `{"type":"assistant","message":{"content":7}}`, "known"},
		"no replies":           {user, ""},
		"empty":                {"", ""},
		"far from the end":     {reply("early") + strings.Repeat(`{"type":"user","message":{"content":"`+strings.Repeat("x", 1000)+`"}}`+"\n", 600), "early"},
	} {
		t.Run(name, func(t *testing.T) {
			a, home := setup(t)
			write(t, filepath.Join(home, ".claude", "projects", "-tmp-demo", id+".jsonl"), tc.transcript)
			if got := a.LastReply(id, nil); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
	a, _ := setup(t)
	if got := a.LastReply(id, nil); got != "" {
		t.Errorf("missing folder: %q", got)
	}
}

func TestDraft(t *testing.T) {
	rule := strings.Repeat("─", 60)
	named := strings.Repeat("─", 50) + " demo ──"
	footer := "\n  me@host ~/demo (main) | Opus\n  ⏵⏵ auto mode on (shift+tab to cycle)\n\n\n"
	for name, tc := range map[string]struct {
		screen string
		draft  string
		found  bool
	}{
		"empty":           {"● Done.\n\n" + named + "\n❯\u00a0\n" + rule + footer, "", true},
		"draft":           {named + "\n❯\u00a0fix the login bug\n" + rule + footer, "fix the login bug", true},
		"two lines":       {rule + "\n❯ one\n  two\n" + rule + footer, "one\ntwo", true},
		"blank then text": {rule + "\n❯ \n  two\n" + rule + footer, "two", true},
		"carriage return": {rule + "\r\n❯ \r\n" + rule + "\r\n", "", true},
		"menu instead":    {rule + "\n Settings\n  Theme\n" + rule + footer, "", false},
		"placeholder":     {rule + "\n❯\u00a0\x1b[0m\x1b[2mTry \"fix the tests\"\x1b[0m\r\n" + rule + footer, "", true},
		"styled draft":    {rule + "\n❯\u00a0\x1b[0m\x1b[38;2;2;2;2mhalf\x1b[1Ca\x1b[2Cthought\x1b[0m\r\n" + rule + footer, "half a  thought", true},
		"styled rules":    {"\x1b[38;2;136;136;136m" + rule + "\x1b[0m\n❯\u00a0fix\n\x1b[2m" + rule + "\x1b[0m" + footer, "fix", true},
		"draft then hint": {rule + "\n❯ /ex\x1b[2mit\x1b[22m now\n" + rule + footer, "/ex now", true},
		"no box":          {"$ ls\nREADME.md\n", "", false},
		"old box above":   {rule + "\n❯ \n" + rule + strings.Repeat("\nline", 20), "", false},
		"nothing":         {"", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			draft, found := Adapter{}.Draft(tc.screen)
			if draft != tc.draft || found != tc.found {
				t.Errorf("got %q %v, want %q %v", draft, found, tc.draft, tc.found)
			}
		})
	}
}

func TestIsHelper(t *testing.T) {
	a, home := setup(t)
	project := filepath.Join(home, "demo")
	write(t, filepath.Join(home, ".claude.json"), `{
		"mcpServers": {"notes": {"command": "npx", "args": ["-y", "@demo/notes-mcp"]}, "web": {"type": "http", "url": "https://example.com"}},
		"projects": {"`+project+`": {"mcpServers": {"db": {"command": "/opt/demo/db-mcp", "args": ["--port", "9"]}}}}}`)
	write(t, filepath.Join(project, ".mcp.json"), `{"mcpServers": {"files": {"command": "python3", "args": ["files_mcp.py"]}}}`)

	for command, want := range map[string]bool{
		"caffeinate -i -t 300": true,
		`/bin/sh -c exec 3<&0; "$@" & watcher=$!; wait sh /usr/bin/git -c a=b fsmonitor--daemon run`: true,
		"/usr/bin/git -c a=b fsmonitor--daemon run":                                                  true,
		"/Users/demo/go/bin/gopls":                                                                   true,
		"node /usr/lib/node_modules/typescript-language-server --x":                                  true,
		"npm exec @demo/notes-mcp":                                                                   true,
		"/opt/demo/db-mcp --port 9":                                                                  true,
		"python3 files_mcp.py":                                                                       true,

		"python3 train.py":        false,
		"npm run dev":             false,
		"git rebase main":         false,
		"tail -f gopls":           false,
		"":                        false,
		"/bin/zsh -c npm run dev": false,
		"/bin/zsh -c source /Users/demo/.claude/shell-snapshots/snapshot-zsh-1.sh && eval 'git fsmonitor--daemon run": false,
		"/bin/zsh -c source /Users/demo/.claude/shell-snapshots/snapshot-zsh-1.sh && eval 'python3 files_mcp.py'":     false,
	} {
		if got := a.IsHelper(proc.Process{Command: command}, project, nil); got != want {
			t.Errorf("IsHelper(%q) = %v", command, got)
		}
	}
	if a.IsHelper(proc.Process{Command: "/opt/demo/db-mcp --port 9"}, home, nil) {
		t.Error("used another project's MCP server")
	}
}
