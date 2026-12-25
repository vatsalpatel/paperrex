// fakeclaude stands in for Claude Code in tests. It reports status and a resume
// record like the real one, draws an input box, and quits on /exit.
package main

import (
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/vatsalpatel/paperrex/internal/termproto"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "-p" {
		answer()
		return
	}
	id := os.Getenv("FAKE_ID")
	if len(os.Args) > 2 && os.Args[1] == "--resume" {
		id = os.Args[2]
	}
	token := os.Getenv(termproto.TokenEnv)
	os.Unsetenv(termproto.TokenEnv)

	raw := exec.Command("stty", "raw", "-echo")
	raw.Stdin = os.Stdin
	raw.Run()
	defer func() {
		sane := exec.Command("stty", "sane")
		sane.Stdin = os.Stdin
		sane.Run()
	}()

	record, _ := json.Marshal(map[string]any{"sessionId": id, "status": "idle", "args": os.Args[1:]})
	path := filepath.Join(os.Getenv("CLAUDE_CONFIG_DIR"), "sessions", strconv.Itoa(os.Getpid())+".json")
	os.WriteFile(path, record, 0o600)

	argv := append([]string{"claude", "--resume", id}, keptFlags()...)
	cwd, _ := os.Getwd()
	out := os.Stdout.WriteString
	out(termproto.Resume(token, os.Getpid(), time.Now(), cwd, argv))
	state := os.Getenv("FAKE_STATE")
	if state == "" {
		state = "idle"
	}
	out(termproto.Status("claude-code", state, ""))

	if os.Getenv("FAKE_JOB") != "" {
		job := exec.Command("sleep", "600")
		job.Start()
		defer job.Process.Kill()
	}

	input := os.Getenv("FAKE_DRAFT")
	buf := make([]byte, 64)
	asking := false
	for {
		rule := strings.Repeat("─", 40)
		shown := input
		if shown == "" {
			shown = "\x1b[2mTry \"fix the tests\"\x1b[0m"
		}
		out("\x1b[2J\x1b[Hfake claude " + id + "\r\n" + rule + "\r\n❯\u00a0" + shown + "\r\n" + rule + "\r\n  status line\r\n")
		if asking {
			out("\x1b[2J\x1b[H  The following will stop when you exit:\r\n\r\n  scheduled task · " + os.Getenv("FAKE_TASK") + "\r\n\r\n  ❯ 1. Exit and stop tasks\r\n    3. Stay\r\n\r\n  enter to confirm · esc to cancel\r\n")
		}
		n, err := os.Stdin.Read(buf)
		if err != nil {
			return
		}
		for _, b := range buf[:n] {
			switch {
			case asking && b == '\r':
				os.Remove(path)
				return
			case asking:
				asking = b != 0x1b
			case b == '\r' && input == "/exit" && os.Getenv("FAKE_TASK") != "":
				asking, input = true, ""
			case b == '\r' && input == "/exit" && os.Getenv("FAKE_STUBBORN") == "":
				os.Remove(path)
				return
			case b == '\r':
				input = ""
			case b >= ' ' && b < 0x7f:
				input += string(b)
			}
		}
	}
}

func keptFlags() []string {
	for i, a := range os.Args {
		if a == "--model" {
			return os.Args[i : i+2]
		}
	}
	return nil
}

// answer picks the conversation that mentions FAKE_PICK.
func answer() {
	prompt, _ := io.ReadAll(os.Stdin)
	os.WriteFile(os.Getenv("FAKE_ASKED"), []byte(strings.Join(os.Args, " ")+"\n"+string(prompt)), 0o600)
	var list []map[string]any
	json.Unmarshal(prompt[strings.Index(string(prompt), "Conversations:\n")+len("Conversations:\n"):], &list)
	word := os.Getenv("FAKE_PICK")
	matches := []map[string]any{}
	for _, c := range list {
		if text, _ := json.Marshal(c); strings.Contains(string(text), word) {
			matches = append(matches, map[string]any{"number": c["number"], "reason": "because of " + word})
		}
	}
	json.NewEncoder(os.Stdout).Encode(map[string]any{"structured_output": map[string]any{"matches": matches}})
}
