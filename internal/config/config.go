// Package config reads ~/.config/paperrex/config.yaml.
package config

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Nap       Nap      `yaml:"nap"`
	Wake      Wake     `yaml:"wake"`
	KeepAwake []string `yaml:"keep_awake"`
	Servers   Servers  `yaml:"servers"`
	Schedule  Schedule `yaml:"schedule"`
	Find      Find     `yaml:"find"`
	Alerts    Alerts   `yaml:"alerts"`
}

type Nap struct {
	AfterMinutes         int     `yaml:"after_minutes"`
	Mode                 string  `yaml:"mode"`
	PressureSwapGB       float64 `yaml:"pressure_swap_gb"`
	CheckIntervalSeconds int     `yaml:"check_interval_seconds"`
	// Mark is how a sleeping tab stands out: icon, name or both.
	Mark string `yaml:"mark"`
}

type Wake struct {
	Mode string `yaml:"mode"`
}

type Schedule struct {
	Enabled bool     `yaml:"enabled"`
	NapAt   string   `yaml:"nap_at"`
	WakeAt  string   `yaml:"wake_at"`
	Days    []string `yaml:"days"`
	Servers Servers  `yaml:"servers"`
}

type Find struct {
	Agent bool `yaml:"agent"`
}

type Alerts struct {
	// BlockedAfterMinutes is 0 when alerts are off.
	BlockedAfterMinutes int `yaml:"blocked_after_minutes"`
	// MemoryGB is 0 when the alert is off.
	MemoryGB float64 `yaml:"memory_gb"`
}

// Servers is "all" or a list of host labels. Empty means all.
type Servers []string

func (s *Servers) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		if node.Value != "all" {
			return errors.New(`servers must be "all" or a list of host labels`)
		}
		*s = nil
		return nil
	}
	return node.Decode((*[]string)(s))
}

func (s Servers) Include(label string) bool { return len(s) == 0 || slices.Contains(s, label) }

func Default() Config {
	return Config{
		Nap:      Nap{AfterMinutes: 60, Mode: "idle", PressureSwapGB: 2, CheckIntervalSeconds: 60, Mark: "icon"},
		Wake:     Wake{Mode: "prompt"},
		Schedule: Schedule{NapAt: "19:00", WakeAt: "09:00", Days: []string{"mon", "tue", "wed", "thu", "fri"}},
	}
}

func DefaultPath(home string) string {
	if v := os.Getenv("XDG_CONFIG_HOME"); filepath.IsAbs(v) {
		return filepath.Join(v, "paperrex", "config.yaml")
	}
	return filepath.Join(home, ".config", "paperrex", "config.yaml")
}

func Load(file string) (Config, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return Default(), nil
	}
	if err != nil {
		return Config{}, err
	}
	c, err := Parse(data)
	if err != nil {
		return Config{}, errors.New(file + ": " + err.Error())
	}
	return c, nil
}

func Parse(data []byte) (Config, error) {
	c := Default()
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, err
	}
	if err := c.validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

func (c Config) validate() error {
	var errs []error
	fail := func(msg string) { errs = append(errs, errors.New(msg)) }

	if c.Nap.AfterMinutes < 1 {
		fail("nap.after_minutes must be 1 or more")
	}
	if c.Nap.CheckIntervalSeconds < 5 {
		fail("nap.check_interval_seconds must be 5 or more")
	}
	switch c.Nap.Mode {
	case "idle", "pressure", "both":
	default:
		fail("nap.mode must be idle, pressure or both, not " + c.Nap.Mode)
	}
	switch c.Nap.Mark {
	case "icon", "name", "both":
	default:
		fail("nap.mark must be icon, name or both, not " + c.Nap.Mark)
	}
	if c.Nap.PressureSwapGB < 0 {
		fail("nap.pressure_swap_gb can't be negative")
	}
	if c.Alerts.BlockedAfterMinutes < 0 {
		fail("alerts.blocked_after_minutes can't be negative")
	}
	if c.Alerts.MemoryGB < 0 {
		fail("alerts.memory_gb can't be negative")
	}
	switch c.Wake.Mode {
	case "prompt", "auto":
	default:
		fail("wake.mode must be prompt or auto, not " + c.Wake.Mode)
	}
	if err := c.Schedule.validate(); err != nil {
		fail("schedule: " + err.Error())
	}
	for _, entry := range c.KeepAwake {
		if _, err := path.Match(entry, ""); err != nil {
			fail("keep_awake: bad pattern " + entry)
		}
		parts := strings.SplitN(entry, "/", 3)
		if len(parts) == 2 || slices.Contains(parts, "") {
			fail("keep_awake: " + strconv.Quote(entry) + " must be a tab name or server/session/tab")
		}
	}
	return errors.Join(errs...)
}

func (c Config) NapAfter() time.Duration { return time.Duration(c.Nap.AfterMinutes) * time.Minute }

func (n Nap) MarksName() bool { return n.Mark == "name" || n.Mark == "both" }

// MarksIcon also holds without a usable config.
func (n Nap) MarksIcon() bool { return n.Mark != "name" }

func (c Config) SwapLimit() int64 { return int64(c.Nap.PressureSwapGB * (1 << 30)) }

func (c Config) CheckInterval() time.Duration {
	return time.Duration(c.Nap.CheckIntervalSeconds) * time.Second
}

// KeepsAwake returns the entry that matches a tab. An entry without a slash
// matches the tab name on any server. One with slashes is server/session/tab.
func (c Config) KeepsAwake(server, session, tab string) (string, bool) {
	for _, entry := range c.KeepAwake {
		if Names(entry, server, session, tab) {
			return entry, true
		}
	}
	return "", false
}

// Names says whether a tab name or a server/session/tab path means this tab.
func Names(entry, server, session, tab string) bool {
	if !strings.Contains(entry, "/") {
		return matches(entry, tab)
	}
	parts := strings.SplitN(entry, "/", 3)
	return len(parts) == 3 && matches(parts[0], server) && matches(parts[1], session) && matches(parts[2], tab)
}

// matches lets a * cover a slash too, because names aren't paths.
func matches(pattern, name string) bool {
	flat := func(s string) string { return strings.ReplaceAll(s, "/", "\x00") }
	ok, _ := path.Match(flat(pattern), flat(name))
	return ok
}
