// Package doctor checks what paperrex depends on and says how to fix it.
package doctor

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/vatsalpatel/paperrex/internal/config"
	"github.com/vatsalpatel/paperrex/internal/doctor/trustrule"
	"github.com/vatsalpatel/paperrex/internal/napper"
	"github.com/vatsalpatel/paperrex/internal/rex"
)

type Level int

const (
	OK Level = iota
	Warn
	Fail
)

type Check struct {
	Level Level
	Text  string
	Fix   []string
}

type Input struct {
	Run        rex.Runner
	RexError   error
	Executable string
	ConfigPath string
	ConfigErr  error
	Config     config.Config
	StateDir   string
	Napper     *napper.Napper
	Skill      string
}

func Run(ctx context.Context, in Input) []Check {
	checks := []Check{checkConfig(in), checkState(in.StateDir), CheckPath(in.Executable), checkSkill(in.Skill)}
	if in.RexError != nil {
		return append(checks, Check{Fail, "rex isn't on PATH", []string{"Install Rex, or open a new terminal so PATH includes it."}})
	}
	checks = append(checks, checkTrust(ctx, in.Run))

	n := *in.Napper
	clients, warnings, err := n.Clients(ctx, in.Run)
	if err != nil {
		return append(checks, Check{Fail, "Rex didn't answer: " + err.Error(), nil})
	}
	scan, err := n.Scan(ctx, clients)
	if err != nil {
		return append(checks, Check{Fail, err.Error(), nil})
	}
	for _, w := range append(warnings, scan.Warnings...) {
		checks = append(checks, Check{Warn, w, nil})
	}
	checks = append(checks, checkServers(scan, clients), checkFocus(ctx, scan))
	return append(checks, checkHook(scan))
}

func checkConfig(in Input) Check {
	if in.ConfigErr != nil {
		return Check{Fail, "config: " + in.ConfigErr.Error(), nil}
	}
	if _, err := os.Stat(in.ConfigPath); err != nil {
		return Check{OK, "config: none at " + in.ConfigPath + ", using the defaults", nil}
	}
	return Check{OK, "config: " + in.ConfigPath, nil}
}

func checkState(dir string) Check {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Check{Fail, "state folder: " + err.Error(), nil}
	}
	f, err := os.CreateTemp(dir, ".doctor-*")
	if err != nil {
		return Check{Fail, "state folder isn't writable: " + err.Error(), nil}
	}
	f.Close()
	os.Remove(f.Name())
	return Check{OK, "state folder: " + dir, nil}
}

func CheckPath(executable string) Check {
	fix := []string{"Run go install github.com/vatsalpatel/paperrex/cmd/prx@latest and put ~/go/bin on PATH. That's where Go installs programs by default."}
	found, err := exec.LookPath("prx")
	if err != nil {
		return Check{Fail, "prx isn't on PATH, so Rex can't bring sleeping screens back after a restart", fix}
	}
	if !sameFile(found, executable) {
		return Check{Warn, "prx on PATH is " + found + ", but this is " + executable, fix}
	}
	return Check{OK, "prx is on PATH: " + found, nil}
}

func sameFile(a, b string) bool {
	x, errX := filepath.EvalSymlinks(a)
	y, errY := filepath.EvalSymlinks(b)
	return errX == nil && errY == nil && x == y
}

var (
	sleepRule = regexp.MustCompile(`(?m)^\s+command: prx sleep <id>\s*$`)
	startRule = regexp.MustCompile(`(?m)^\s+command: prx <one of daemon, top>\s*$`)
)

// MissingRules returns the init.lua that Rex reads, and the lines it lacks.
func MissingRules(ctx context.Context, run rex.Runner) (string, []string, error) {
	out, err := run(ctx, "config", "check")
	if err != nil {
		return "", nil, errors.New("rex config check: " + err.Error())
	}
	file := "~/.config/rex/init.lua"
	first, _, _ := strings.Cut(string(out), "\n")
	if path, ok := strings.CutPrefix(first, "path: "); ok {
		file = path
	}
	var missing []string
	if !sleepRule.Match(out) {
		missing = append(missing, trustrule.Line)
	}
	if !startRule.Match(out) {
		missing = append(missing, trustrule.Start)
	}
	return file, missing, nil
}

func checkTrust(ctx context.Context, run rex.Runner) Check {
	_, missing, err := MissingRules(ctx, run)
	fix := []string{"Run prx setup. It shows the lines for init.lua and adds them if you agree."}
	switch {
	case err != nil:
		return Check{Fail, err.Error(), nil}
	case slices.Contains(missing, trustrule.Line):
		return Check{Fail, "Rex has no trust rule for prx sleep, so a server restart turns sleeping tabs into plain shells", fix}
	case len(missing) > 0:
		return Check{Warn, "Rex has no trust rule for prx daemon, so it won't start again after a server restart", fix}
	}
	return Check{OK, "Rex trusts prx, if each server has loaded this init.lua", nil}
}

func checkServers(scan napper.Scan, clients []*rex.Client) Check {
	if len(clients) == 0 {
		return Check{Fail, "no Rex server to look at", nil}
	}
	var names []string
	for _, c := range clients {
		names = append(names, c.Server.Label)
	}
	return Check{OK, "Rex servers: " + strings.Join(names, ", ") + " (" + strconv.Itoa(len(scan.Panes)) + " panes)", nil}
}

func checkFocus(ctx context.Context, scan napper.Scan) Check {
	for _, ref := range scan.Panes {
		ok, err := ref.Client.HasMode(ctx, ref.Pane, 1004)
		switch {
		case err != nil:
			return Check{Warn, "focus reporting: " + err.Error(), nil}
		case ok:
			return Check{OK, "focus reporting is there for auto wake", nil}
		}
		return Check{Warn, "Rex doesn't list focus reporting (mode 1004), which auto wake will need", nil}
	}
	return Check{Warn, "focus reporting not checked, no panes open", nil}
}

func checkSkill(file string) Check {
	if _, err := os.Stat(file); err != nil {
		return Check{Warn, "Claude Code has no prx skill. It's only needed if a Claude looks after your other tabs", []string{"Run prx setup to add it."}}
	}
	return Check{OK, "Claude Code has the prx skill", nil}
}

func checkHook(scan napper.Scan) Check {
	if len(scan.Tabs) == 0 {
		return Check{Warn, "Claude hook not checked, no Claude is running", nil}
	}
	missing := 0
	for _, t := range scan.Tabs {
		if !t.HasResumeRecord() {
			missing++
		}
	}
	if missing > 0 {
		return Check{Warn, strconv.Itoa(missing) + " of " + strconv.Itoa(len(scan.Tabs)) + " agents gave Rex no resume record, so they can't nap",
			[]string{"Run rex skill setup, then restart those agents."}}
	}
	return Check{OK, "Claude hook works, all " + strconv.Itoa(len(scan.Tabs)) + " agents have a resume record", nil}
}
