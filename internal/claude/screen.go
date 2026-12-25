package claude

import (
	"strconv"
	"strings"
)

const (
	promptChar = "❯"
	minRule    = 10
	// Claude draws a few lines under the input box: the status line, the mode
	// and hints. A box further up than this is left over from an older redraw.
	maxBelowBox = 10
	// Enough for a long draft, and far less than a whole scrollback.
	maxLines = 300
)

// Draft finds the input box, which is a ❯ line between two horizontal rules.
// Claude shows its own suggestions in there as faint text, so faint text
// doesn't count.
func (Adapter) Draft(screen string) (string, bool) {
	raw := strings.Split(screen, "\n")
	lines := parseLines(raw[max(len(raw)-maxLines, 0):])
	for len(lines) > 0 && clean(lines[len(lines)-1].all) == "" {
		lines = lines[:len(lines)-1]
	}
	bottom := lastRule(lines, len(lines))
	if bottom < 0 || len(lines)-1-bottom > maxBelowBox {
		return "", false
	}
	top := lastRule(lines, bottom)
	if top < 0 || top+1 >= bottom {
		return "", false
	}
	first, ok := strings.CutPrefix(clean(lines[top+1].solid), promptChar)
	if !ok {
		return "", false
	}
	parts := []string{clean(first)}
	for _, l := range lines[top+2 : bottom] {
		parts = append(parts, clean(l.solid))
	}
	return strings.TrimSpace(strings.Join(parts, "\n")), true
}

type line struct {
	all   string
	solid string
}

func parseLines(raw []string) []line {
	lines := make([]line, len(raw))
	faint := false
	for i, r := range raw {
		var all, solid strings.Builder
		put := func(s string) {
			all.WriteString(s)
			if !faint {
				solid.WriteString(s)
			}
		}
		for r != "" {
			text, rest, found := strings.Cut(r, "\x1b")
			put(text)
			if !found {
				break
			}
			var params string
			var final byte
			params, final, r = escape(rest)
			switch final {
			case 'm':
				faint = applySGR(faint, params)
			case 'C':
				n, err := strconv.Atoi(params)
				if err != nil {
					n = 1
				}
				put(strings.Repeat(" ", min(max(n, 1), 1000)))
			}
		}
		lines[i] = line{all: all.String(), solid: solid.String()}
	}
	return lines
}

// escape splits what follows an ESC into a CSI sequence's parameters and final
// byte, and the text after it. Other sequences come back with no final byte.
func escape(s string) (string, byte, string) {
	switch {
	case strings.HasPrefix(s, "["):
		for i := 1; i < len(s); i++ {
			if s[i] >= 0x40 && s[i] <= 0x7e {
				return s[1:i], s[i], s[i+1:]
			}
		}
		return "", 0, ""
	case strings.HasPrefix(s, "]"):
		end := strings.IndexAny(s, "\a\x1b")
		if end < 0 {
			return "", 0, ""
		}
		return "", 0, strings.TrimPrefix(s[end+1:], "\\")
	case s == "":
		return "", 0, ""
	}
	return "", 0, s[1:]
}

func applySGR(faint bool, params string) bool {
	codes := strings.Split(params, ";")
	for i := 0; i < len(codes); i++ {
		switch codes[i] {
		case "", "0", "22":
			faint = false
		case "2":
			faint = true
		case "38", "48", "58":
			// The color's own numbers follow, and one of them may be a 2.
			if i+1 < len(codes) && codes[i+1] == "2" {
				i += 4
			} else {
				i += 2
			}
		}
	}
	return faint
}

func lastRule(lines []line, before int) int {
	for i := before - 1; i >= 0; i-- {
		if strings.HasPrefix(clean(lines[i].all), strings.Repeat("─", minRule)) {
			return i
		}
	}
	return -1
}

func clean(s string) string { return strings.Trim(s, " \r\t\u00a0") }
