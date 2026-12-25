package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/vatsalpatel/paperrex/internal/index"
	"github.com/vatsalpatel/paperrex/internal/ui"
)

const maxLocalAnswers = 10

func (a *app) find(ctx context.Context, question string) error {
	if a.configErr != nil {
		return a.configErr
	}
	if strings.TrimSpace(question) == "" {
		return errUsage
	}
	progress := func(line string) { fmt.Fprintln(os.Stderr, line) }
	progress("searching your conversations…")
	entries := index.Load(ctx, a.napper.Adapters)
	scan, places, note := a.places(ctx)
	matches, heading, err := a.search(ctx, question, entries, places, progress)
	if err != nil {
		return err
	}
	why := map[string]string{}
	found := make([]index.Entry, len(matches))
	for i, m := range matches {
		found[i] = m.Entry
		why[m.ID] = m.Why
	}
	if note != "" {
		heading += " · " + note
	}
	picked, err := ui.Picker{
		Home: a.home, Why: why,
		Load:     func() []index.Entry { return found },
		FullText: index.FullText,
		Places:   func() (map[string]index.Place, string) { return places, heading },
	}.Run()
	if err != nil {
		return err
	}
	return a.open(ctx, picked, scan)
}

// search ranks locally, and lets an agent pick when that isn't clear.
func (a *app) search(ctx context.Context, question string, entries []index.Entry, places map[string]index.Place, progress func(string)) ([]index.Match, string, error) {
	matches := index.Rank(ctx, entries, places, question)
	if ctx.Err() != nil {
		return nil, "", ctx.Err()
	}

	heading := "best matches"
	if a.config.Find.Agent && len(entries) > 0 && !index.Clear(matches) {
		candidates := index.Candidates(matches, entries)
		asked := a.napper.Adapters[0]
		progress("asking " + asked.Name() + " about the summaries of " + strconv.Itoa(len(candidates)) + " of them…")
		picked, err := index.Ask(ctx, asked, question, candidates, places, a.home, time.Now())
		switch {
		case ctx.Err() != nil:
			return nil, "", ctx.Err()
		case err != nil:
			heading = "local matches only, " + err.Error()
		case len(picked) == 0:
			heading = asked.Name() + " found nothing that fits, so these are the local matches"
		default:
			matches, heading = picked, asked.Name()+" picked these"
		}
	}
	if len(matches) == 0 {
		return nil, "", errors.New("nothing matches: " + strings.Join(index.Words(question), " "))
	}
	return matches[:min(len(matches), maxLocalAnswers)], heading, nil
}
