package napper

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/vatsalpatel/paperrex/internal/config"
	"github.com/vatsalpatel/paperrex/internal/rex"
)

const maxParallel = 8

// Scan is one look at every pane of the chosen servers.
type Scan struct {
	Tabs  []Tab
	Panes map[string]PaneRef
	// Warnings covers servers and panes that couldn't be read.
	Warnings []string
}

type PaneRef struct {
	Client *rex.Client
	Pane   rex.Pane
	// Program is nil when Rex sees no foreground process.
	Program *rex.Process
	Asleep  bool
}

func (n *Napper) Scan(ctx context.Context, clients []*rex.Client) (Scan, error) {
	procs, err := n.Processes(ctx)
	if err != nil {
		return Scan{}, errors.New("reading the process table: " + err.Error())
	}
	now := time.Now()
	scan := Scan{Panes: map[string]PaneRef{}}
	var refs []PaneRef
	for _, c := range clients {
		c.Connect(ctx)
		defer c.Close()
		panes, err := c.Panes(ctx)
		if err != nil {
			scan.Warnings = append(scan.Warnings, c.Server.Label+": "+err.Error())
			continue
		}
		for _, p := range panes {
			ref := PaneRef{Client: c, Pane: p}
			refs = append(refs, ref)
			scan.Panes[p.BlockID] = ref
		}
	}

	type result struct {
		ref PaneRef
		tab Tab
		ok  bool
		err error
	}
	results := make([]result, len(refs))
	slots := make(chan struct{}, maxParallel)
	var wg sync.WaitGroup
	for i, ref := range refs {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			running, err := ref.Client.Processes(ctx, ref.Pane)
			if err != nil {
				results[i] = result{ref: ref, err: err}
				return
			}
			ref.Program = running.Foreground
			tab, ok, err := n.inspect(ctx, ref.Client, ref.Pane, running, procs, now, daemon)
			if !ok && err == nil {
				ref.Asleep, err = asleep(ctx, ref.Client, ref.Pane, running)
			}
			results[i] = result{ref, tab, ok, err}
		})
	}
	wg.Wait()
	for i, r := range results {
		scan.Panes[r.ref.Pane.BlockID] = r.ref
		switch {
		case r.err != nil:
			scan.Warnings = append(scan.Warnings, refs[i].Client.Server.Label+"/"+refs[i].Pane.Tab+": "+r.err.Error())
		case r.ok:
			scan.Tabs = append(scan.Tabs, r.tab)
		}
	}
	return scan, nil
}

// Clients picks the servers from the config that run on this machine.
func (n *Napper) Clients(ctx context.Context, run rex.Runner) ([]*rex.Client, []string, error) {
	return clients(ctx, run, n.Config.Servers)
}

// AllClients ignores the servers setting, which only limits napping. Finding
// and waking a conversation must see every tab, or a running one could be opened
// twice.
func (n *Napper) AllClients(ctx context.Context, run rex.Runner) ([]*rex.Client, []string, error) {
	return clients(ctx, run, nil)
}

func clients(ctx context.Context, run rex.Runner, wanted config.Servers) ([]*rex.Client, []string, error) {
	servers, err := rex.Servers(ctx, run)
	if err != nil {
		return nil, nil, err
	}
	var clients []*rex.Client
	var warnings []string
	known := map[string]bool{}
	for _, s := range servers {
		known[s.Label] = true
		if !wanted.Include(s.Label) {
			continue
		}
		if !s.Local() {
			warnings = append(warnings, s.Label+": skipped, paperrex only handles servers on this machine")
			continue
		}
		clients = append(clients, rex.NewClient(run, s))
	}
	for _, label := range wanted {
		if !known[label] {
			warnings = append(warnings, "servers: Rex knows no host named "+label)
		}
	}
	return clients, warnings, nil
}
