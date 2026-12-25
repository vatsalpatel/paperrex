// Package termproto writes the two terminal protocols paperrex speaks:
// Program Status (OSC 7501) and Program Resume (OSC 7577).
package termproto

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
	"time"

	"github.com/vatsalpatel/paperrex/internal/human"
)

const (
	// The app picks the tab's icon. Rex has one for sleep, and shows a terminal
	// for paperrex.
	SleepApp = "sleep"
	PlainApp = "paperrex"
	TokenEnv = "OSC7577_TOKEN"

	st = "\x1b\\"
)

func Status(app, state, msg string) string {
	return "\x1b]7501;state=" + state + ":app=" + app + ":msg=" + b64(msg) + st
}

func ClearStatus() string {
	return "\x1b]7501;state=clear" + st
}

// Resume returns "" when the terminal gave no token, which means it does not
// support the protocol.
func Resume(token string, pid int, now time.Time, cwd string, argv []string) string {
	if token == "" || len(argv) == 0 {
		return ""
	}
	encoded := make([]string, len(argv))
	for i, a := range argv {
		encoded[i] = b64(a)
	}
	body := head(pid, now) + ":argv=" + strings.Join(encoded, ",")
	if cwd != "" {
		body += ":cwd=" + b64(cwd)
	}
	return seal(body, token)
}

func ClearResume(token string, pid int, now time.Time) string {
	if token == "" {
		return ""
	}
	return seal(head(pid, now)+":clear=1", token)
}

func head(pid int, now time.Time) string {
	return "pid=" + strconv.Itoa(pid) + ":time=" + strconv.FormatInt(now.Unix(), 10)
}

func seal(body, token string) string {
	sum := sha256.Sum256([]byte(body + ":" + token))
	return "\x1b]7577;" + body + ":mac=" + hex.EncodeToString(sum[:]) + st
}

func b64(s string) string {
	return base64.StdEncoding.EncodeToString([]byte(s))
}

// Title sets the terminal's title.
func Title(text string) string { return "\x1b]2;" + human.OneLine(text) + st }

// Notify asks the terminal for a desktop notification (OSC 777).
func Notify(title, body string) string {
	plain := strings.NewReplacer(";", ",", "\x1b", "", "\a", "")
	return "\x1b]777;notify;" + plain.Replace(title) + ";" + plain.Replace(body) + st
}
