package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/vatsalpatel/paperrex/internal/config"
	"github.com/vatsalpatel/paperrex/internal/dash"
	"github.com/vatsalpatel/paperrex/internal/human"
	"github.com/vatsalpatel/paperrex/internal/index"
	"github.com/vatsalpatel/paperrex/internal/rex"
)

// The commands in this file are for agents. They never open a screen.

// tabInfo is one tab in prx ls --json. Fields may be added, not renamed.
type tabInfo struct {
	ID           string     `json:"id"`
	Server       string     `json:"server"`
	Session      string     `json:"session"`
	Tab          string     `json:"tab"`
	Agent        string     `json:"agent"`
	Conversation string     `json:"conversation"`
	Group        string     `json:"group"`
	State        string     `json:"state"`
	WaitingFor   string     `json:"waiting_for,omitempty"`
	Since        *time.Time `json:"since"`
	MemoryBytes  *int64     `json:"memory_bytes,omitempty"`
	FreedBytes   *int64     `json:"freed_bytes,omitempty"`
	Folder       string     `json:"folder"`
	KeptAwake    bool       `json:"kept_awake"`
	NapsAt       *time.Time `json:"naps_at"`
	WontNap      string     `json:"wont_nap_because,omitempty"`
}

func (t tabInfo) where() string { return human.OneLine(t.Server + "/" + t.Session + "/" + t.Tab) }

var groupNames = map[dash.Group]string{
	dash.NeedsYou: "needs_you", dash.Working: "working", dash.Idle: "idle", dash.Asleep: "asleep",
}

// tabs lists every agent and sleeping tab, in the order of the dashboard.
func (b *board) tabs() ([]tabInfo, dash.Snapshot, error) {
	snap, err := b.look()
	if err != nil {
		return nil, snap, err
	}
	naps, err := b.store.List()
	if err != nil {
		return nil, snap, err
	}
	when := func(t time.Time) *time.Time {
		if t.IsZero() {
			return nil
		}
		return &t
	}
	tabs := []tabInfo{}
	for _, r := range snap.Rows {
		if r.Group == dash.Other {
			continue
		}
		_, kept := b.config.KeepsAwake(r.Server, r.Session, r.Tab)
		info := tabInfo{
			ID: r.BlockID, Server: r.Server, Session: r.Session, Tab: r.Tab,
			Group: groupNames[r.Group], State: r.State, Since: when(r.Since),
			KeptAwake: kept || r.Pinned, NapsAt: when(r.NapAt), WontNap: r.Held,
		}
		if r.State == "blocked" {
			info.WaitingFor = r.Note
		}
		if t, ok := b.agent(r.BlockID); ok {
			info.Agent, info.Conversation = t.Agent.Name(), t.Conversation()
			info.MemoryBytes, info.Folder = &t.Memory, t.Program.CWD
		}
		if r.Group == dash.Asleep {
			for _, n := range naps {
				if n.BlockID == r.BlockID {
					info.Agent, info.Conversation = n.Agent, n.ConversationID
					info.FreedBytes, info.Folder = &n.FreedBytes, n.CWD
				}
			}
		}
		tabs = append(tabs, info)
	}
	scan := b.scanned()
	for _, n := range naps {
		if _, ok := scan.Panes[n.BlockID]; ok || scan.Running(n.ConversationID) {
			continue
		}
		tabs = append(tabs, tabInfo{
			ID: n.BlockID, Server: n.Server, Session: n.Session, Tab: n.Tab, Agent: n.Agent, Conversation: n.ConversationID,
			Group: "asleep", State: "tab closed", Since: when(n.NappedAt), FreedBytes: &n.FreedBytes, Folder: n.CWD,
		})
	}
	return tabs, snap, nil
}

func printJSON(v any) error {
	out := json.NewEncoder(os.Stdout)
	out.SetEscapeHTML(false)
	out.SetIndent("", "  ")
	return out.Encode(v)
}

func (a *app) lsJSON(ctx context.Context) error {
	if err := a.ready(); err != nil {
		return err
	}
	tabs, snap, err := a.board(ctx, rex.ReadOnly(a.run)).tabs()
	if err != nil {
		return err
	}
	return printJSON(struct {
		Daemon   bool      `json:"daemon_running"`
		Warnings []string  `json:"warnings"`
		Tabs     []tabInfo `json:"tabs"`
	}{snap.Napping, append([]string{}, snap.Warnings...), tabs})
}

// names says whether an argument means this tab. It takes what keep_awake
// takes, but ignores upper and lower case.
func names(target, server, session, tab string) bool {
	low := strings.ToLower
	return strings.EqualFold(target, tab) || config.Names(low(target), low(server), low(session), low(tab))
}

func (t tabInfo) named(target string) bool {
	return target == t.ID || strings.EqualFold(target, t.Conversation) || names(target, t.Server, t.Session, t.Tab)
}

func (t tabInfo) namedExactly(target string) bool {
	return target == t.ID || strings.EqualFold(target, t.Conversation) || strings.EqualFold(target, t.Tab) || !strings.ContainsAny(target, "*?[")
}

func named(tabs []tabInfo, target string) ([]tabInfo, error) {
	var found []tabInfo
	for _, t := range tabs {
		if t.named(target) {
			found = append(found, t)
		}
	}
	if len(found) == 0 {
		return nil, errors.New("no agent or sleeping tab matches " + target)
	}
	return found, nil
}

func (a *app) peek(ctx context.Context, target string) error {
	if err := a.ready(); err != nil {
		return err
	}
	b := a.board(ctx, rex.ReadOnly(a.run))
	tabs, snap, err := b.tabs()
	if err != nil {
		return err
	}
	warn(snap.Warnings)
	found, err := named(tabs, target)
	if err != nil {
		return err
	}
	if len(found) > 1 {
		lines := []string{"several tabs match " + target + ", use an ID:"}
		for _, t := range found {
			lines = append(lines, "  "+t.ID+"  "+t.where())
		}
		return errors.New(strings.Join(lines, "\n"))
	}
	text, err := b.peek(found[0].ID)
	if err != nil {
		return err
	}
	fmt.Println(strings.TrimSpace(human.Printable(text)))
	return nil
}

func warn(warnings []string) {
	for _, w := range warnings {
		fmt.Fprintln(os.Stderr, "warning:", human.OneLine(w))
	}
}

func (a *app) napTabs(ctx context.Context, targets []string) error {
	if err := a.ready(); err != nil {
		return err
	}
	b := a.board(ctx, a.run)
	tabs, snap, err := b.tabs()
	if err != nil {
		return err
	}
	warn(snap.Warnings)

	exact := map[string]bool{}
	var chosen []tabInfo
	for _, target := range targets {
		found, err := named(tabs, target)
		if err != nil {
			return errors.New(err.Error() + ", so nothing was napped")
		}
		for _, t := range found {
			exact[t.ID] = exact[t.ID] || t.namedExactly(target)
			if !slices.ContainsFunc(chosen, func(c tabInfo) bool { return c.ID == t.ID }) {
				chosen = append(chosen, t)
			}
		}
	}

	awake := 0
	for _, t := range chosen {
		if t.Group == "asleep" {
			fmt.Println(t.where() + " is asleep already")
			continue
		}
		if t.ID == os.Getenv("REX_BLOCK") {
			awake++
			fmt.Println("didn't nap " + t.where() + ": it's the tab that asked")
			continue
		}
		how := b.napper.NapMatch
		if exact[t.ID] {
			how = b.napper.NapNow
		}
		done, err := b.napWith(t.ID, how)
		if err != nil {
			awake++
			done = err.Error()
		}
		fmt.Println(done)
	}
	if awake > 0 {
		return errors.New("stayed awake: " + fmt.Sprint(awake))
	}
	return nil
}

type foundInfo struct {
	ID string `json:"id"`
	// Place is open, asleep or closed.
	Place       string    `json:"place"`
	Tab         string    `json:"tab,omitempty"`
	Name        string    `json:"name"`
	Folder      string    `json:"folder"`
	LastUsed    time.Time `json:"last_used"`
	AllWords    bool      `json:"all_words_match"`
	FirstPrompt string    `json:"first_prompt,omitempty"`
	LastReply   string    `json:"last_reply,omitempty"`
}

const maxFoundRunes = 300

func (a *app) findJSON(ctx context.Context, question string) error {
	if a.configErr != nil {
		return a.configErr
	}
	if strings.TrimSpace(question) == "" {
		return errUsage
	}
	short := func(s string) string {
		r := []rune(human.OneLine(s))
		return string(r[:min(len(r), maxFoundRunes)])
	}
	entries := index.Load(ctx, a.napper.Adapters)
	_, places, note := a.places(ctx)
	matches := index.Rank(ctx, entries, places, question)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	kinds := map[index.Kind]string{index.Nowhere: "closed", index.Closed: "closed", index.Open: "open", index.Asleep: "asleep"}
	found := []foundInfo{}
	for _, m := range matches[:min(len(matches), maxLocalAnswers)] {
		p := places[strings.ToLower(m.ID)]
		found = append(found, foundInfo{
			ID: m.ID, Place: kinds[p.Kind], Tab: short(p.Tab), Name: short(m.DisplayName(p)), Folder: m.CWD,
			LastUsed: m.UpdatedAt, AllWords: m.All, FirstPrompt: short(m.FirstPrompt), LastReply: short(m.LastReply),
		})
	}
	warnings := []string{}
	if note != "" {
		warnings = append(warnings, note)
	}
	return printJSON(struct {
		Warnings []string    `json:"warnings"`
		Matches  []foundInfo `json:"matches"`
	}{warnings, found})
}

func (a *app) openID(ctx context.Context, id string, background bool) error {
	if err := a.ready(); err != nil {
		return err
	}
	entries := index.Load(ctx, a.napper.Adapters)
	i := slices.IndexFunc(entries, func(e index.Entry) bool { return strings.EqualFold(e.ID, id) })
	if i < 0 {
		return errors.New("no conversation has the ID " + id + ". prx find --json lists IDs")
	}
	// Two of these at once must not both find the conversation closed.
	unlock, err := a.store.NapLock()
	if err != nil {
		return err
	}
	defer unlock()
	scan, places, note := a.places(ctx)
	if scan.Panes == nil {
		return errors.New(note)
	}
	if len(scan.Warnings) > 0 {
		return errors.New("didn't open it, because it may run in a tab that can't be read: " + human.OneLine(scan.Warnings[0]))
	}
	how := newTab
	if background {
		how = newTabBehind
	}
	place := places[strings.ToLower(id)]
	done, err := a.bring(ctx, entries[i], place, scan, how)
	if err == nil && place.Kind != index.Open && !a.showsUp(ctx, id) {
		done += ". It hasn't started yet, so look at its tab before you open it again"
	}
	return say(done, err)
}

// showsUp waits until a scan would find the conversation open.
func (a *app) showsUp(ctx context.Context, id string) bool {
	for deadline := time.Now().Add(startupTime); time.Now().Before(deadline) && ctx.Err() == nil; {
		if _, places, _ := a.places(ctx); places[strings.ToLower(id)].Kind == index.Open {
			a.store.Opened(id)
			return true
		}
		time.Sleep(300 * time.Millisecond)
	}
	return false
}
