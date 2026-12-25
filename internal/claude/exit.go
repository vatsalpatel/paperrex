package claude

import "strings"

// ExitQuestion finds the menu that Claude shows after /exit when quitting would
// stop something, such as a scheduled task. Its first choice stops the task.
// It returns what would stop.
func (Adapter) ExitQuestion(screen string) (string, bool) {
	raw := strings.Split(screen, "\n")
	var lines []string
	for _, l := range parseLines(raw[max(len(raw)-maxLines, 0):]) {
		if text := clean(l.all); text != "" {
			lines = append(lines, text)
		}
	}
	if len(lines) == 0 || !strings.Contains(strings.ToLower(lines[len(lines)-1]), "esc to cancel") {
		return "", false
	}
	var stops []string
	listing := false
	for _, l := range lines {
		switch {
		case strings.HasPrefix(l, "The following will stop"):
			listing, stops = true, nil
		case strings.HasPrefix(l, promptChar):
			listing = false
		case listing:
			stops = append(stops, l)
		}
	}
	return strings.Join(stops, ", "), true
}
