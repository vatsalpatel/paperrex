package claude

import "testing"

func TestExitQuestion(t *testing.T) {
	menu := "● Done.\n\n▔▔▔▔▔▔\n  Background work is running\n  The following will stop when you exit:\n\n  scheduled task · runs once in 6h · water the plants\n\n" +
		"  \x1b[36m❯ 1. Exit and stop tasks\x1b[0m\n    2. Move to background and exit\n    3. Stay\n\n  \x1b[2menter to confirm · esc to cancel\x1b[0m\n\n"
	for name, tc := range map[string]struct {
		screen string
		stops  string
		asked  bool
	}{
		"scheduled task": {menu, "scheduled task · runs once in 6h · water the plants", true},
		"other wording":  {"Really quit?\n❯ Yes\n  No\nEnter to confirm · Esc to cancel", "", true},
		"input box":      {"The menu says esc to cancel.\n──────────────\n❯ \n──────────────\n  status line", "", false},
		"shell":          {"$ ", "", false},
		"nothing":        {"", "", false},
	} {
		if stops, asked := (Adapter{}).ExitQuestion(tc.screen); stops != tc.stops || asked != tc.asked {
			t.Errorf("%s: %q, %v", name, stops, asked)
		}
	}
}
