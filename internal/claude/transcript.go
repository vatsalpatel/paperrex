package claude

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
)

const firstWindow = 256 << 10

func (a Adapter) Saved(id string, env []string) bool {
	_, ok := a.transcript(id, env)
	return ok
}

func (a Adapter) LastReply(id string, env []string) string {
	path, ok := a.transcript(id, env)
	if !ok {
		return ""
	}
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return ""
	}
	// Transcripts reach hundreds of megabytes and the last reply is near the end.
	size := info.Size()
	for window := int64(firstWindow); ; window *= 8 {
		start := max(size-window, 0)
		tail, err := io.ReadAll(io.NewSectionReader(f, start, size-start))
		if err != nil {
			return ""
		}
		if reply := lastReply(tail); reply != "" {
			return reply
		}
		if start == 0 {
			return ""
		}
	}
}

// The file is found by ID alone, because the folder name encodes the directory
// Claude started in and that can differ from where it is now.
func (a Adapter) transcript(id string, env []string) (string, bool) {
	if !uuid.MatchString(id) {
		return "", false
	}
	// A glob would list every transcript of every project.
	projects := filepath.Join(a.dir(env), "projects")
	folders, _ := os.ReadDir(projects)
	for _, f := range folders {
		path := filepath.Join(projects, f.Name(), id+".jsonl")
		if _, err := os.Stat(path); err == nil {
			return path, true
		}
	}
	return "", false
}

func lastReply(data []byte) string {
	lines := bytes.Split(data, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		if !bytes.Contains(lines[i], []byte(`"assistant"`)) {
			continue
		}
		if text := replyText(lines[i]); text != "" {
			return text
		}
	}
	return ""
}

// replyText returns "" for anything it can't read, including a line that was
// cut off.
func replyText(line []byte) string {
	m, ok := parseMessage(line)
	if !ok || m.kind != "assistant" {
		return ""
	}
	return m.text
}
