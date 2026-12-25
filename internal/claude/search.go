package claude

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"

	"github.com/vatsalpatel/paperrex/internal/agent"
)

const searchBlock = 1 << 20

// Mentions looks for the raw bytes first and parses only the lines that have
// them, because most of a transcript is tool output.
func (Adapter) Mentions(ctx context.Context, c agent.Conversation, terms []string) []bool {
	found := make([]bool, len(terms))
	missing := len(terms)
	f, err := os.Open(c.Path)
	if err != nil {
		return found
	}
	defer f.Close()

	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	needles := make([][]byte, len(terms))
	for i, t := range terms {
		needles[i] = []byte(escape.Replace(t))
	}

	buf := make([]byte, 0, 2*searchBlock)
	for missing > 0 && ctx.Err() == nil {
		if cap(buf)-len(buf) < searchBlock {
			buf = append(make([]byte, 0, 2*cap(buf)), buf...)
		}
		n, err := f.Read(buf[len(buf) : len(buf)+searchBlock])
		buf = buf[:len(buf)+n]
		if err != nil && err != io.EOF {
			return found
		}
		// Only whole lines get searched. A cut-off last line can't be parsed
		// anyway.
		end := bytes.LastIndexByte(buf[len(buf)-n:], '\n')
		if end >= 0 {
			end += len(buf) - n + 1
			whole := buf[:end]
			lower := asciiLower(whole)
			for i := range terms {
				if !found[i] && mentioned(whole, lower, needles[i], terms[i]) {
					found[i] = true
					missing--
				}
			}
			buf = buf[:copy(buf, buf[end:])]
		}
		if err == io.EOF {
			break
		}
	}
	return found
}

func mentioned(block, lower, needle []byte, term string) bool {
	for at := 0; at < len(lower); {
		hit := bytes.Index(lower[at:], needle)
		if hit < 0 {
			return false
		}
		hit += at
		start := bytes.LastIndexByte(block[:hit], '\n') + 1
		end := len(block)
		if i := bytes.IndexByte(block[hit:], '\n'); i >= 0 {
			end = hit + i
		}
		if m, ok := parseMessage(block[start:end]); ok && !m.meta && strings.Contains(strings.ToLower(m.text), term) {
			return true
		}
		at = end + 1
	}
	return false
}

func asciiLower(b []byte) []byte {
	out := make([]byte, len(b))
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		out[i] = c
	}
	return out
}
