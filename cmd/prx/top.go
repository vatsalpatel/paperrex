package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/vatsalpatel/paperrex/internal/dash"
	"github.com/vatsalpatel/paperrex/internal/human"
	"github.com/vatsalpatel/paperrex/internal/index"
	"github.com/vatsalpatel/paperrex/internal/mem"
	"github.com/vatsalpatel/paperrex/internal/napper"
	"github.com/vatsalpatel/paperrex/internal/proc"
	"github.com/vatsalpatel/paperrex/internal/rex"
	"github.com/vatsalpatel/paperrex/internal/state"
	"github.com/vatsalpatel/paperrex/internal/ui"
)

// startupTime is how long a resumed agent may take to show up in a scan.
const startupTime = 15 * time.Second

// board connects the dashboard to Rex. Actions use the last finished scan.
type board struct {
	*app
	ctx     context.Context
	mu      sync.Mutex
	last    napper.Scan
	replies map[string]string
	// opened holds when conversations got a new tab, by lowercase ID.
	opened map[string]time.Time
	// hosts is run with a memory for the server list.
	hosts rex.Runner
	// napping lets a nap finish after the dashboard closes.
	napping sync.WaitGroup
}

func (a *app) board(ctx context.Context, hosts rex.Runner) *board {
	return &board{app: a, ctx: ctx, replies: map[string]string{}, opened: map[string]time.Time{}, hosts: hosts}
}

func (a *app) top(ctx context.Context) error {
	if err := a.ready(); err != nil {
		return err
	}
	useFewCores()
	comeBack("top")
	b := a.board(ctx, rex.RememberServers(a.run, time.Minute))
	err := ui.Top{
		Scan:  b.look,
		Usage: func() (proc.Table, error) { return proc.Snapshot(ctx) },
		Jump:  b.jump,
		Wake:  b.wakeUp,
		Nap:   b.nap,
		Pin:   b.pin,

		Peek:   b.peek,
		Losses: b.losses,
		Close:  b.close,

		Home:     a.home,
		Load:     func() []index.Entry { return index.Load(ctx, a.napper.Adapters) },
		Places:   func() (map[string]index.Place, string) { return b.lastPlaces(), "" },
		FullText: index.FullText,
		Ask:      b.ask,
		Open:     b.open,
	}.Run()
	b.napping.Wait()
	return err
}

func (b *board) look() (dash.Snapshot, error) {
	clients, warnings, err := b.napper.AllClients(b.ctx, b.hosts)
	if err != nil {
		return dash.Snapshot{}, err
	}
	m := napper.Moment{Now: time.Now(), Swap: -1}
	if b.config.Nap.Mode != "idle" {
		if swap, err := mem.SwapUsed(); err == nil {
			m.Swap = swap
		}
	}
	n := *b.napper
	n.Early = func(server string) bool { return m.Early(b.config, server) }
	scan, err := n.Scan(b.ctx, clients)
	if err != nil {
		return dash.Snapshot{}, err
	}
	naps, listErr := b.store.List()
	pins, pinsErr := b.store.Pins()
	b.mu.Lock()
	b.last = scan
	b.mu.Unlock()

	snap := dash.Build(dash.Input{
		Scan: scan, Naps: naps, Pins: pins, Config: b.config, Napping: b.store.DaemonRunning(), Reply: b.reply, Moment: m,
	})
	snap.Freed = b.store.FreedSince(m.Now.AddDate(0, 0, -7))
	snap.Warnings = append(warnings, snap.Warnings...)
	if err := errors.Join(listErr, pinsErr); err != nil {
		snap.Warnings = append(snap.Warnings, err.Error())
	}
	return snap, nil
}

// reply reads a transcript once per finished turn. Only one scan runs at a
// time, except right after an action.
func (b *board) reply(t napper.Tab) string {
	key := t.Conversation() + " " + t.Facts.IdleSince().Format(time.RFC3339Nano)
	b.mu.Lock()
	text, ok := b.replies[key]
	b.mu.Unlock()
	if !ok {
		text = t.LastReply()
		b.mu.Lock()
		b.replies[key] = text
		b.mu.Unlock()
	}
	return text
}

func (b *board) scanned() napper.Scan {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.last
}

func (b *board) jump(blockID string) (string, error) {
	scan := b.scanned()
	ref, ok := scan.Panes[blockID]
	if !ok {
		return "", errors.New("that pane is gone")
	}
	return jump(b.ctx, ref)
}

func (b *board) lastPlaces() map[string]index.Place {
	naps, _ := b.store.List()
	history, _ := b.store.History()
	return index.Places(b.scanned(), naps, history)
}

func (b *board) ask(question string) ([]index.Match, string, error) {
	if !b.config.Find.Agent {
		return nil, "", errors.New("asking Claude is off, set find.agent: true in " + human.Path(b.configPath, b.home) + " and reopen prx top")
	}
	entries := index.Load(b.ctx, b.napper.Adapters)
	return b.search(b.ctx, question, entries, b.lastPlaces(), func(string) {})
}

// open looks at every tab again first. The list on screen can be old, and a
// conversation must not run twice.
func (b *board) open(entry index.Entry) (string, error) {
	if os.Getenv("REX_BLOCK") == "" {
		return "", errors.New("prx top has to run in a Rex tab to open another one. prx r resumes it right here")
	}
	id := strings.ToLower(entry.ID)
	b.mu.Lock()
	recent := time.Since(b.opened[id]) < startupTime
	b.mu.Unlock()
	if recent {
		return "", errors.New("it was just opened, give it a moment")
	}
	scan, places, note := b.places(b.ctx)
	if scan.Panes == nil {
		return "", errors.New(note)
	}
	if len(scan.Warnings) > 0 {
		return "", errors.New("didn't open it, because it may run in a tab that can't be read: " + human.OneLine(scan.Warnings[0]))
	}
	done, err := b.bring(b.ctx, entry, places[id], scan, newTab)
	if err == nil {
		b.mu.Lock()
		b.opened[id] = time.Now()
		b.mu.Unlock()
	}
	return done, err
}

func (b *board) wakeUp(blockID string) (string, error) {
	naps, _ := b.store.List()
	i := slices.IndexFunc(naps, func(n state.Nap) bool { return n.BlockID == blockID })
	if i < 0 {
		return "", errors.New("it's awake already")
	}
	if err := wakeElsewhere(b.ctx, b.scanned(), naps[i]); err != nil {
		return "", err
	}
	return "woke " + human.OneLine(naps[i].Tab), nil
}

func (b *board) nap(blockID string) (string, error) { return b.napWith(blockID, b.napper.NapNow) }

func (b *board) napWith(blockID string, how func(context.Context, napper.Tab) (state.Nap, error)) (string, error) {
	scan := b.scanned()
	i := slices.IndexFunc(scan.Tabs, func(t napper.Tab) bool { return t.Pane.BlockID == blockID })
	if i < 0 {
		return "", errors.New("no agent in that pane")
	}
	b.napping.Add(1)
	defer b.napping.Done()
	nap, err := how(b.ctx, scan.Tabs[i])
	if err != nil {
		return "", errors.New("didn't nap " + scan.Tabs[i].Where() + ": " + err.Error())
	}
	return "napped " + scan.Tabs[i].Where() + ", freed " + human.Bytes(nap.FreedBytes), nil
}

func (b *board) agent(blockID string) (napper.Tab, bool) {
	tabs := b.scanned().Tabs
	i := slices.IndexFunc(tabs, func(t napper.Tab) bool { return t.Pane.BlockID == blockID })
	if i < 0 {
		return napper.Tab{}, false
	}
	return tabs[i], true
}

func (b *board) peek(blockID string) (string, error) {
	text := ""
	if t, ok := b.agent(blockID); ok {
		text = t.LastReply()
	} else {
		naps, _ := b.store.List()
		i := slices.IndexFunc(naps, func(n state.Nap) bool { return n.BlockID == blockID })
		if i < 0 {
			return "", errors.New("no agent in that pane")
		}
		text = naps[i].LastReply
		for _, a := range b.napper.Adapters {
			if a.Name() == naps[i].Agent {
				text = cmp.Or(a.LastReply(naps[i].ConversationID, naps[i].Env), text)
			}
		}
	}
	if strings.TrimSpace(text) == "" {
		return "", errors.New("it hasn't replied yet")
	}
	return text, nil
}

func (b *board) losses(blockID string) ([]string, error) {
	if t, ok := b.agent(blockID); ok {
		return b.napper.Losses(b.ctx, t)
	}
	ref, ok := b.scanned().Panes[blockID]
	if !ok {
		return nil, errors.New("that pane is gone")
	}
	return nil, napper.StillAsleep(b.ctx, ref.Client, ref.Pane)
}

func (b *board) close(blockID string) (string, error) {
	scan := b.scanned()
	ref, ok := scan.Panes[blockID]
	if !ok {
		return "", errors.New("that pane is gone")
	}
	// Its tab name stays searchable this way.
	if err := b.store.Remember(scan.Seen(time.Now())); err != nil {
		return "", err
	}
	if err := ref.Client.ClosePane(b.ctx, ref.Pane); err != nil {
		return "", err
	}
	if err := b.store.Pin(blockID, false); err != nil {
		return "", errors.New("closed it, but it stays in the kept awake list: " + err.Error())
	}
	return "closed " + human.OneLine(ref.Pane.Tab) + ", / finds its conversation", nil
}

func (b *board) pin(blockID string, on bool) (string, error) {
	if err := b.store.Pin(blockID, on); err != nil {
		return "", err
	}
	if on {
		return "it stays awake until you press k again", nil
	}
	scan := b.scanned()
	if ref, ok := scan.Panes[blockID]; ok {
		if entry, kept := b.config.KeepsAwake(ref.Client.Server.Label, ref.Pane.Session, ref.Pane.Tab); kept {
			return "still kept awake by " + entry + " in " + human.Path(b.configPath, b.home), nil
		}
	}
	return "it may nap again", nil
}

// say prints what a jump outside the dashboard has to tell.
func say(note string, err error) error {
	if note != "" {
		fmt.Println(note)
	}
	return err
}
