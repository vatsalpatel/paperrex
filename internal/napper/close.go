package napper

import (
	"context"
	"errors"

	"github.com/vatsalpatel/paperrex/internal/rex"
)

// Losses looks at a pane again and says what closing it would lose. The
// conversation itself stays on disk, unless that is one of the losses.
func (n *Napper) Losses(ctx context.Context, t Tab) ([]string, error) {
	t, err := n.refresh(ctx, t, user)
	if err != nil {
		return nil, err
	}
	losses := busyReasons(t.Facts)
	for _, job := range t.Facts.Jobs {
		losses = append(losses, "running "+job)
	}
	var env []string
	if t.resume != nil {
		env = t.resume.Env
	}
	if id := t.Conversation(); id == "" || !t.Agent.Saved(id, env) {
		losses = append(losses, "its conversation isn't saved on disk")
	}
	if !t.Facts.ScreenRead {
		screen, err := t.Client.Screen(ctx, t.Pane)
		if err != nil {
			return nil, err
		}
		t.Facts.Draft, t.Facts.HasInput = t.Agent.Draft(screen)
	}
	switch {
	case t.Facts.Draft != "":
		losses = append(losses, "unsent draft in the input box")
	case !t.Facts.HasInput && len(losses) == 0:
		losses = append(losses, "maybe a draft, because its input box isn't visible")
	}
	return losses, nil
}

// StillAsleep returns an error unless the pane shows the sleeping screen.
func StillAsleep(ctx context.Context, c *rex.Client, p rex.Pane) error {
	asleep, err := Sleeping(ctx, c, p)
	if err == nil && !asleep {
		err = errors.New("it isn't asleep anymore")
	}
	return err
}
