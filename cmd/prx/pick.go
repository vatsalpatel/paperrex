package main

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/vatsalpatel/paperrex/internal/human"
	"github.com/vatsalpatel/paperrex/internal/index"
	"github.com/vatsalpatel/paperrex/internal/napper"
	"github.com/vatsalpatel/paperrex/internal/rex"
	"github.com/vatsalpatel/paperrex/internal/state"
	"github.com/vatsalpatel/paperrex/internal/ui"
)

func (a *app) pick(ctx context.Context) error {
	if a.configErr != nil {
		return a.configErr
	}
	// Written by the picker's Places call, which has returned by the time a pick
	// goes through.
	var scan napper.Scan
	picked, err := ui.Picker{
		Home:     a.home,
		Load:     func() []index.Entry { return index.Load(ctx, a.napper.Adapters) },
		FullText: index.FullText,
		Places: func() (map[string]index.Place, string) {
			var places map[string]index.Place
			var note string
			scan, places, note = a.places(ctx)
			return places, note
		},
	}.Run()
	if err != nil {
		return err
	}
	return a.open(ctx, picked, scan)
}

func (a *app) open(ctx context.Context, picked ui.Picker, scan napper.Scan) error {
	if picked.Pick == ui.Cancelled {
		return nil
	}
	how := newTab
	if picked.Pick == ui.OpenHere {
		how = resumeHere
	}
	return say(a.bring(ctx, picked.Chosen, picked.Place, scan, how))
}

type opening int

const (
	newTab opening = iota
	// newTabBehind leaves the user's screen where it is.
	newTabBehind
	// resumeHere replaces this program.
	resumeHere
)

// bring jumps to a conversation, wakes it, or resumes it.
func (a *app) bring(ctx context.Context, entry index.Entry, place index.Place, scan napper.Scan, how opening) (string, error) {
	here, inRex := scan.Panes[os.Getenv("REX_BLOCK")]
	switch place.Kind {
	case index.Open:
		a.store.Opened(entry.ID)
		if how == newTabBehind {
			return "it's open already in " + place.Pane.Where(), nil
		}
		return jump(ctx, *place.Pane)
	case index.Asleep:
		asleep, err := napper.Sleeping(ctx, place.Pane.Client, place.Pane.Pane)
		if err != nil {
			return "", err
		}
		if asleep && how == newTabBehind {
			if err := napper.WakeScreen(ctx, scan, *place.Nap); err != nil {
				return "", err
			}
			return "woke " + place.Pane.Where(), nil
		}
		if asleep {
			if err := place.Pane.Client.Key(ctx, place.Pane.Pane, "w"); err != nil {
				return "", err
			}
			return jump(ctx, *place.Pane)
		}
	}

	if where, err := a.starting(entry.ID, scan); err != nil {
		return "", err
	} else if where != "" {
		return "", errors.New("it was opened a moment ago and is still starting, in " + where + ". If that failed, close that tab")
	}

	command, cwd := entry.Agent.ResumeCommand(entry.ID), entry.CWD
	var env []string
	if place.Nap != nil {
		command, cwd, env = place.Nap.Command, place.Nap.CWD, place.Nap.Env
	}
	if cwd == "" {
		return "", errors.New("can't tell which folder it ran in, so it can't be resumed")
	}
	if _, err := os.Stat(cwd); err != nil {
		return "", errors.New("its folder is gone: " + err.Error())
	}
	forget := func() error {
		if place.Nap != nil {
			return a.store.Delete(place.Nap.ID)
		}
		return nil
	}
	if how == resumeHere {
		err := become(command, cwd, env, forget)
		if place.Nap != nil {
			err = errors.Join(err, a.store.Save(*place.Nap))
		}
		return "", errors.Join(errors.New("can't resume it"), err)
	}
	if !inRex {
		return "", errors.New("a new tab needs Rex, and this isn't a Rex pane. Enter resumes it here")
	}
	label := human.OneLine(entry.DisplayName(place))
	if r := []rune(label); len(r) > 30 {
		label = string(r[:30])
	}
	if len(env) > 0 {
		command = append(append([]string{"env"}, env...), command...)
	}
	started := func(pane rex.Pane) error {
		return a.store.StartOpening(entry.ID, state.Opening{BlockID: pane.BlockID, At: time.Now()})
	}
	if err := openTab(ctx, here, label, cwd, command, how == newTab, started); err != nil {
		return "", err
	}
	note := "opened " + label
	if !a.config.Servers.Include(here.Client.Server.Label) {
		note += ". It won't nap, because the servers setting leaves out " + here.Client.Server.Label
	}
	return note, forget()
}

// slowStart is how long a tab may sit at its shell before the start counts as
// failed. A busy Mac can take more than startupTime.
const slowStart = 2 * time.Minute

// starting returns the tab where the conversation's agent is about to run, or
// "". A slow start looks like a closed conversation in a scan.
func (a *app) starting(id string, scan napper.Scan) (string, error) {
	o, ok, err := a.store.Opening(id)
	if err != nil || !ok {
		return "", err
	}
	ref, ok := scan.Panes[o.BlockID]
	if !ok || ref.AtShell() && time.Since(o.At) > slowStart {
		return "", nil
	}
	return ref.Where(), nil
}

// places says where every conversation lives, with a note when it couldn't see
// all tabs.
func (a *app) places(ctx context.Context) (napper.Scan, map[string]index.Place, string) {
	scan, note := a.seeTabs(ctx)
	naps, _ := a.store.List()
	history, _ := a.store.History()
	return scan, index.Places(scan, naps, history), note
}

func (a *app) seeTabs(ctx context.Context) (napper.Scan, string) {
	if a.rexErr != nil {
		return napper.Scan{}, "no Rex, so open tabs aren't shown"
	}
	run := rex.ReadOnly(a.run)
	clients, warnings, err := a.napper.AllClients(ctx, run)
	if err != nil {
		return napper.Scan{}, "can't see open tabs: " + err.Error()
	}
	// These clients press keys and move focus after a pick.
	for i, c := range clients {
		clients[i] = rex.NewClient(a.run, c.Server)
	}
	scan, err := a.napper.Scan(ctx, clients)
	if err != nil {
		return napper.Scan{}, "can't see open tabs: " + err.Error()
	}
	if err := a.store.Remember(scan.Seen(time.Now())); err != nil {
		return scan, "history: " + err.Error()
	}
	if missed := append(warnings, scan.Warnings...); len(missed) > 0 {
		return scan, "some tabs weren't checked: " + missed[0]
	}
	return scan, ""
}

// jump brings a tab to the front. Focusing it only changes what the server
// calls active, and the app doesn't always follow, even within a session. So it
// asks the app as well, which can be refused. Then it says where the tab is.
func jump(ctx context.Context, to napper.PaneRef) (string, error) {
	if err := to.Client.Focus(ctx, to.Pane); err != nil {
		return "", err
	}
	where := to.Where()
	if err := to.Client.Show(ctx, to.Pane); err != nil {
		return "It's open in " + where + ". Rex didn't switch to it, turn on Remote Control in the app to allow that.", nil
	}
	return "It's open in " + where, nil
}

// openTab types the command into a new shell instead of running it as the
// tab's own program. Without a shell under it, the agent couldn't nap later.
func openTab(ctx context.Context, here napper.PaneRef, label, cwd string, command []string, show bool, started func(rex.Pane) error) error {
	pane, err := here.Client.OpenShell(ctx, here.Pane.SessionID, label, cwd, show)
	if err != nil {
		return err
	}
	if err := napper.WaitForShell(ctx, here.Client, pane); err != nil {
		return errors.New("opened a tab, but its shell didn't start: " + err.Error())
	}
	if err := started(pane); err != nil {
		return err
	}
	if err := napper.TypeLine(ctx, here.Client, pane, " "+quoteAll(command)); err != nil {
		return err
	}
	// The tab is there either way, so a refusal isn't an error.
	if show {
		here.Client.Show(ctx, pane)
	}
	return nil
}
