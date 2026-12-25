// Package claude is the Claude Code adapter. It is the only package that reads
// Claude Code's own files, which are undocumented and can change in any release.
package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/vatsalpatel/paperrex/internal/agent"
)

const configDirEnv = "CLAUDE_CONFIG_DIR"

var uuid = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

type Adapter struct {
	home string
}

var _ agent.Adapter = Adapter{}

func New(home string) Adapter { return Adapter{home: home} }

func (Adapter) Name() string { return "claude" }

// SkillFile is where Claude looks for a skill of the user.
func (a Adapter) SkillFile(name string) string {
	return filepath.Join(a.dir(nil), "skills", name, "SKILL.md")
}

func (Adapter) QuitCommand() string { return "/exit" }

// Matches goes by argv0 first, because the native install runs a file named
// after its version, such as 2.1.357.
func (Adapter) Matches(p agent.Program) bool {
	for _, s := range []string{p.Argv0, p.Name, p.Script} {
		if s != "" && filepath.Base(s) == "claude" {
			return true
		}
	}
	return false
}

func (Adapter) ConversationID(resume []string) (string, bool) {
	for i, arg := range resume {
		if arg == "--resume" && i+1 < len(resume) && uuid.MatchString(resume[i+1]) {
			return resume[i+1], true
		}
	}
	return "", false
}

func (a Adapter) OwnRecord(pid int, env []string) (agent.OwnRecord, bool) {
	data, err := os.ReadFile(filepath.Join(a.dir(env), "sessions", strconv.Itoa(pid)+".json"))
	if err != nil {
		return agent.OwnRecord{}, false
	}
	var raw struct {
		SessionID       string `json:"sessionId"`
		Name            string `json:"name"`
		Status          string `json:"status"`
		StatusUpdatedAt int64  `json:"statusUpdatedAt"`
	}
	if json.Unmarshal(data, &raw) != nil || raw.SessionID == "" || raw.Status == "" {
		return agent.OwnRecord{}, false
	}
	rec := agent.OwnRecord{
		ConversationID: raw.SessionID,
		Name:           raw.Name,
		Status:         raw.Status,
		Idle:           raw.Status == "idle",
	}
	if raw.StatusUpdatedAt > 0 {
		rec.Since = time.UnixMilli(raw.StatusUpdatedAt)
	}
	return rec, true
}

func (a Adapter) dir(env []string) string {
	for _, e := range env {
		if v, ok := strings.CutPrefix(e, configDirEnv+"="); ok && v != "" {
			return v
		}
	}
	if v := os.Getenv(configDirEnv); v != "" {
		return v
	}
	return filepath.Join(a.home, ".claude")
}
