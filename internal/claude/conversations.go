package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/vatsalpatel/paperrex/internal/agent"
)

const (
	headWindow = 256 << 10
	tailWindow = 256 << 10
	readers    = 4
)

func (Adapter) ResumeCommand(id string) []string { return []string{"claude", "--resume", id} }

func (a Adapter) Conversations(ctx context.Context) []agent.Conversation {
	paths, err := filepath.Glob(filepath.Join(a.dir(nil), "projects", "*", "*.jsonl"))
	if err != nil {
		return nil
	}
	found := make([]*agent.Conversation, len(paths))
	next := make(chan int)
	var wg sync.WaitGroup
	for range readers {
		wg.Go(func() {
			for i := range next {
				if c, ok := summarize(paths[i]); ok {
					found[i] = &c
				}
			}
		})
	}
	for i := range paths {
		if ctx.Err() != nil {
			break
		}
		next <- i
	}
	close(next)
	wg.Wait()
	var out []agent.Conversation
	for _, c := range found {
		if c != nil {
			out = append(out, *c)
		}
	}
	return out
}

// summarize reads both ends of a transcript. The first prompt is at the start,
// and Claude repeats the name and title often enough for them to be at the end.
func summarize(path string) (agent.Conversation, bool) {
	id := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	if !uuid.MatchString(id) {
		return agent.Conversation{}, false
	}
	f, err := os.Open(path)
	if err != nil {
		return agent.Conversation{}, false
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return agent.Conversation{}, false
	}
	size := info.Size()
	c := agent.Conversation{ID: id, Path: path, UpdatedAt: info.ModTime()}
	project := filepath.Base(filepath.Dir(path))

	head, err := io.ReadAll(io.NewSectionReader(f, 0, min(headWindow, size)))
	if err != nil {
		return agent.Conversation{}, false
	}
	tail := head
	if size > headWindow {
		if tail, err = io.ReadAll(io.NewSectionReader(f, size-min(tailWindow, size), tailWindow)); err != nil {
			return agent.Conversation{}, false
		}
	}

	for line := range bytes.Lines(head) {
		if c.CWD != "" && c.FirstPrompt != "" {
			break
		}
		if c.CWD == "" && bytes.Contains(line, []byte(`"cwd"`)) {
			c.CWD = folder(line, project)
		}
		if c.FirstPrompt == "" && bytes.Contains(line, []byte(`"user"`)) {
			c.FirstPrompt = prompt(line)
		}
	}
	for line := range bytes.Lines(tail) {
		switch {
		case bytes.HasPrefix(line, []byte(`{"type":"custom-title"`)), bytes.HasPrefix(line, []byte(`{"type":"ai-title"`)):
			var t struct {
				Custom string `json:"customTitle"`
				AI     string `json:"aiTitle"`
			}
			if json.Unmarshal(line, &t) != nil {
				continue
			}
			if t.Custom != "" {
				c.Name = t.Custom
			}
			if t.AI != "" {
				c.Title = t.AI
			}
		case c.CWD == "" && bytes.Contains(line, []byte(`"cwd"`)):
			c.CWD = folder(line, project)
		}
	}
	c.LastReply = lastReply(tail)
	return c, c.FirstPrompt != "" || c.LastReply != "" || c.Name != ""
}

// folder returns the line's directory if it is the one Claude filed the
// transcript under, because --resume only looks there.
func folder(line []byte, project string) string {
	var entry struct {
		CWD string `json:"cwd"`
	}
	if json.Unmarshal(line, &entry) != nil {
		return ""
	}
	dashed := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, entry.CWD)
	if dashed != project {
		return ""
	}
	return entry.CWD
}

func prompt(line []byte) string {
	e, ok := parseMessage(line)
	if !ok || e.kind != "user" || e.meta {
		return ""
	}
	// Slash commands and their output are stored as tagged user messages.
	if strings.HasPrefix(e.text, "<") {
		return ""
	}
	return e.text
}

type message struct {
	kind string
	meta bool
	text string
}

// parseMessage returns what the user or Claude wrote, without tool calls, tool
// output or thinking.
func parseMessage(line []byte) (message, bool) {
	var entry struct {
		Type        string `json:"type"`
		IsSidechain bool   `json:"isSidechain"`
		IsMeta      bool   `json:"isMeta"`
		Message     struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &entry) != nil || entry.IsSidechain {
		return message{}, false
	}
	if entry.Type != "user" && entry.Type != "assistant" {
		return message{}, false
	}
	return message{kind: entry.Type, meta: entry.IsMeta, text: contentText(entry.Message.Content)}, true
}

func contentText(content json.RawMessage) string {
	var plain string
	if json.Unmarshal(content, &plain) == nil {
		return strings.TrimSpace(plain)
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(content, &blocks) != nil {
		return ""
	}
	var parts []string
	for _, b := range blocks {
		if text := strings.TrimSpace(b.Text); b.Type == "text" && text != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}
