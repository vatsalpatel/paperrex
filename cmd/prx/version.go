package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"runtime/debug"
	"strings"
	"time"

	"github.com/vatsalpatel/paperrex/internal/human"
	"github.com/vatsalpatel/paperrex/internal/rex"
)

// version is set by package builds. go install leaves it empty and records the
// module version instead.
var version string

func ownVersion() string {
	if version != "" {
		return version
	}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	v := info.Main.Version
	if v != "" && v != "(devel)" {
		return v
	}
	for _, s := range info.Settings {
		if s.Key == "vcs.revision" {
			return "built from " + s.Value[:min(len(s.Value), 12)]
		}
	}
	return "built from source"
}

func (a *app) version(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	fmt.Println("prx", ownVersion())
	if a.rexErr != nil {
		fmt.Println("rex", "not on PATH")
	} else {
		a.printServers(ctx)
	}
	for _, adapter := range a.napper.Adapters {
		fmt.Println(adapter.Name(), firstLine(ctx, adapter.Name(), "--version"))
	}
	fmt.Println("macOS", firstLine(ctx, "sw_vers", "-productVersion"))
	return nil
}

func (a *app) printServers(ctx context.Context) {
	fmt.Println("rex command", strings.TrimPrefix(firstLine(ctx, "rex", "version"), "rex "))
	servers, err := rex.Servers(ctx, a.run)
	if err != nil {
		fmt.Println("rex servers:", err)
		return
	}
	for _, s := range servers {
		if !s.Local() {
			continue
		}
		var about struct {
			Version string `json:"rex_version"`
		}
		out, err := a.run(ctx, "-S", s.Endpoint, "whoami", "--json")
		if err != nil || json.Unmarshal(out, &about) != nil || about.Version == "" {
			about.Version = "didn't answer"
		}
		fmt.Println("rex server", human.OneLine(s.Label), about.Version)
	}
}

func firstLine(ctx context.Context, name string, args ...string) string {
	out, err := exec.CommandContext(ctx, name, args...).Output()
	if err != nil {
		return "unknown"
	}
	line, _, _ := strings.Cut(string(out), "\n")
	return human.OneLine(line)
}
