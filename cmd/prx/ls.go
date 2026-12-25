package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/vatsalpatel/paperrex/internal/human"
	"github.com/vatsalpatel/paperrex/internal/napper"
	"github.com/vatsalpatel/paperrex/internal/rex"
	"github.com/vatsalpatel/paperrex/internal/state"
)

func (a *app) scan(ctx context.Context, run rex.Runner) (napper.Scan, error) {
	if err := a.ready(); err != nil {
		return napper.Scan{}, err
	}
	clients, warnings, err := a.napper.AllClients(ctx, run)
	if err != nil {
		return napper.Scan{}, err
	}
	scan, err := a.napper.Scan(ctx, clients)
	for _, w := range append(warnings, scan.Warnings...) {
		fmt.Fprintln(os.Stderr, "warning:", w)
	}
	return scan, err
}

func (a *app) ls(ctx context.Context) error {
	scan, err := a.scan(ctx, rex.ReadOnly(a.run))
	if err != nil {
		return err
	}
	naps, listErr := a.store.List()
	now := time.Now()
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	row := func(cells ...string) { fmt.Fprintln(w, strings.Join(cells, "\t")) }
	row("SERVER", "SESSION", "TAB", "AGENT", "STATE", "FOR", "MEMORY", "FOLDER")
	for _, t := range scan.Tabs {
		since := "-"
		if at := t.Facts.IdleSince(); !at.IsZero() {
			since = human.Duration(now.Sub(at))
		}
		row(t.Client.Server.Label, human.OneLine(t.Pane.Session), human.OneLine(t.Pane.Tab), t.Agent.Name(),
			t.Facts.State(), since, human.Bytes(t.Memory), human.OneLine(human.Path(t.Program.CWD, a.home)))
	}
	for _, nap := range naps {
		if scan.Running(nap.ConversationID) {
			continue
		}
		session, tab := nap.Session, nap.Tab
		if ref, ok := scan.Panes[nap.BlockID]; ok {
			session, tab = ref.Pane.Session, ref.Pane.Tab
		}
		row(nap.Server, human.OneLine(session), human.OneLine(tab), nap.Agent, napState(scan, nap),
			human.Duration(now.Sub(nap.NappedAt)), "-", human.OneLine(human.Path(nap.CWD, a.home)))
	}
	w.Flush()
	return listErr
}

func napState(scan napper.Scan, nap state.Nap) string {
	ref, ok := scan.Panes[nap.BlockID]
	if !ok {
		return "asleep, tab closed"
	}
	if !ref.Asleep {
		return "asleep, at a shell"
	}
	return "asleep"
}
