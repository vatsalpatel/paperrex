package config

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDefaults(t *testing.T) {
	c, err := Load(filepath.Join(t.TempDir(), "missing.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if c.NapAfter() != time.Hour || c.Wake.Mode != "prompt" || !c.Servers.Include("anything") {
		t.Fatalf("got %+v", c)
	}
	if empty, err := Parse(nil); err != nil || empty.NapAfter() != time.Hour {
		t.Fatalf("empty file: %+v %v", empty, err)
	}
}

func TestParse(t *testing.T) {
	c, err := Parse([]byte("nap:\n  after_minutes: 5\nkeep_awake: [lead]\nservers: [work]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.NapAfter() != 5*time.Minute || c.CheckInterval() != time.Minute {
		t.Errorf("got %+v", c.Nap)
	}
	if !c.Servers.Include("work") || c.Servers.Include("home") {
		t.Errorf("servers = %v", c.Servers)
	}
}

func TestKeepsAwake(t *testing.T) {
	for _, tc := range []struct {
		entry, server, session, tab string
		want                        bool
	}{
		{"lead", "local", "hq", "lead", true},
		{"lead", "work", "ops", "lead", true},
		{"lead", "local", "hq", "lead 2", false},
		{"lead", "local", "lead", "dev", false},
		{"lead*", "local", "hq", "lead 2", true},
		{"local/hq/lead", "local", "hq", "lead", true},
		{"local/hq/lead", "work", "hq", "lead", false},
		{"local/hq/lead", "local", "ops", "lead", false},
		{"work/*/lead", "work", "ops", "lead", true},
		{"work/*/lead", "local", "ops", "lead", false},
		{"work/ops/*", "work", "ops", "a/b", true},
		{"work/ops/a/b", "work", "ops", "a/b", true},
	} {
		c, err := Parse([]byte("keep_awake: ['" + tc.entry + "']"))
		if err != nil {
			t.Fatal(err)
		}
		if _, got := c.KeepsAwake(tc.server, tc.session, tc.tab); got != tc.want {
			t.Errorf("%s on %s/%s/%s = %v", tc.entry, tc.server, tc.session, tc.tab, got)
		}
	}
}

func TestParseRefuses(t *testing.T) {
	for input, want := range map[string]string{
		"nap: {after_minutes: 0}":             "after_minutes",
		"nap: {check_interval_seconds: 1}":    "check_interval_seconds",
		"nap: {mode: always}":                 "idle, pressure or both",
		"wake: {mode: always}":                "prompt or auto",
		"schedule: {nap_at: 7pm}":             "isn't a time",
		"schedule: {days: [monday]}":          "day monday",
		"schedule: {wake_at: '19:00'}":        "the same",
		"alerts: {blocked_after_minutes: -1}": "negative",
		"alerts: {memory_gb: -1}":             "negative",
		"nap: {after_minute: 5}":              "after_minute",
		"keep_awake: ['[']":                   "bad pattern",
		"keep_awake: [hq/lead]":               "server/session/tab",
		"keep_awake: [/hq/lead]":              "server/session/tab",
		"servers: some":                       "servers must be",
	} {
		if _, err := Parse([]byte(input)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: err = %v, want %q", input, err, want)
		}
	}
}

func TestSchedule(t *testing.T) {
	c, err := Parse([]byte("schedule: {enabled: true, servers: [work]}"))
	if err != nil {
		t.Fatal(err)
	}
	at := func(s string) time.Time {
		v, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	// 2030-01-04 is a Friday.
	for now, want := range map[string][2]string{
		"2030-01-04 18:59": {"2030-01-03 19:00", "2030-01-04 09:00"},
		"2030-01-04 19:00": {"2030-01-04 19:00", "2030-01-04 09:00"},
		"2030-01-06 12:00": {"2030-01-04 19:00", "2030-01-04 09:00"},
		"2030-01-07 09:30": {"2030-01-04 19:00", "2030-01-07 09:00"},
	} {
		if got := c.Schedule.LastNap(at(now)); !got.Equal(at(want[0])) {
			t.Errorf("%s: LastNap = %v", now, got)
		}
		if got := c.Schedule.LastWake(at(now)); !got.Equal(at(want[1])) {
			t.Errorf("%s: LastWake = %v", now, got)
		}
	}
	if !Default().Schedule.LastNap(at("2030-01-04 20:00")).IsZero() {
		t.Error("the schedule is on by default")
	}
}
