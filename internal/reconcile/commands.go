package reconcile

import (
	"context"
	"fmt"

	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

// Retry lets the next run try the failed version again.
func (r *Runner) Retry(ctx context.Context, name string) error {
	return r.change(ctx, name, func(facts *state.Component) error {
		if s := facts.Status(); s != state.RolledBack && s != state.Held {
			return fmt.Errorf("component %s is %s; only a rolled back or held component can be retried", name, s)
		}
		facts.Failed, facts.Failure = "", ""
		return nil
	})
}

// Recreate allows the next run to replace the networks that the pending version changes.
func (r *Runner) Recreate(ctx context.Context, name string) error {
	return r.change(ctx, name, func(facts *state.Component) error {
		if s := facts.Status(); s != state.Pending {
			return fmt.Errorf("component %s is %s; only a pending component has a network to recreate", name, s)
		}
		facts.Recreate = true
		return nil
	})
}

// Suspend makes runs leave the component alone until Resume.
func (r *Runner) Suspend(ctx context.Context, name string) error {
	return r.change(ctx, name, func(facts *state.Component) error {
		facts.Suspended = true
		return nil
	})
}

func (r *Runner) Resume(ctx context.Context, name string) error {
	return r.change(ctx, name, func(facts *state.Component) error {
		facts.Suspended = false
		return nil
	})
}

func (r *Runner) change(ctx context.Context, name string, change func(*state.Component) error) error {
	unlock, err := host.WaitForLock(ctx, r.Paths.Runtime)
	if err != nil {
		return err
	}
	defer unlock()
	store := state.Store{Dir: r.Paths.State}
	st, err := store.Load(r.User)
	if err != nil {
		return err
	}
	facts := st.Components[name]
	if facts == nil {
		return noComponent(name)
	}
	if err := change(facts); err != nil {
		return err
	}
	return store.Save(st)
}

func noComponent(name string) error { return fmt.Errorf("there is no component %s", name) }
