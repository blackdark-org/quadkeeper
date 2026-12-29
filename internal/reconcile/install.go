package reconcile

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

// install brings the wanted version onto the host. If its images cannot be downloaded, nothing changes.
func (p *run) install(ctx context.Context, c component.Component, units []component.Unit) error {
	facts := p.state.Components[c.Name]
	images, err := c.Images(p.wanted)
	if err != nil {
		facts.Reason = err.Error()
		return nil
	}
	next := &state.Installation{Version: facts.Wanted, Commit: p.commit, Units: units, Images: map[string]string{}}
	for _, image := range images {
		if err := p.download(ctx, image, next, facts.Installed, facts.LastGood); err != nil {
			if ctx.Err() != nil {
				return err
			}
			facts.Reason = fmt.Sprintf("image %s: %v", image.Reference, err)
			return nil
		}
		local, err := p.Podman.Inspect(ctx, next.Images[image.Reference])
		if err != nil {
			return err
		}
		for i, u := range next.Units {
			if path.Ext(u.Source) == ".container" && image.UsedBy(u.Source) {
				next.Units[i].Healthcheck = c.HasHealthcheck(u.Source, local.Healthcheck)
			}
		}
	}
	pinned := c.Pinned(images, next.Images)
	next.Files = pinned.Paths()
	if err := p.store.Clean(c.Name, facts); err != nil {
		return err
	}
	if err := p.store.SaveVersion(next.Version, pinned); err != nil {
		return err
	}
	if err := p.keepImages(ctx, c.Name); err != nil {
		return err
	}
	return p.apply(ctx, c.Name, next)
}

// download makes an image available and records its digest in next.
// A reference that an earlier version used keeps its digest, so only a changed reference brings a new image.
func (p *run) download(ctx context.Context, image component.Image, next *state.Installation, earlier ...*state.Installation) error {
	reference := image.Reference
	for _, e := range earlier {
		if e != nil && e.Images[image.Reference] != "" {
			reference = e.Images[image.Reference]
			break
		}
	}
	if component.HasDigest(reference) || image.LocalOnly {
		exists, err := p.Podman.Exists(ctx, reference)
		if err != nil {
			return err
		}
		if !exists && image.LocalOnly {
			return errors.New("it is not on the host and Pull=never forbids the download")
		}
		if exists {
			return p.recordDigest(ctx, image, reference, next)
		}
	}
	if err := p.Podman.Pull(ctx, image, reference); err != nil {
		return err
	}
	return p.recordDigest(ctx, image, reference, next)
}

func (p *run) recordDigest(ctx context.Context, image component.Image, reference string, next *state.Installation) error {
	local, err := p.Podman.Inspect(ctx, reference)
	next.Images[image.Reference] = local.Digest
	return err
}

// apply installs a saved version and checks it. Every step can be repeated, so an interrupted run continues here.
func (p *run) apply(ctx context.Context, name string, next *state.Installation) error {
	c, err := p.plan(ctx, name, next)
	if err != nil {
		return err
	}
	reason, err := p.replace(ctx, name, c)
	if err != nil {
		return err
	}
	if reason != "" {
		return p.fail(ctx, name, reason)
	}
	facts := p.state.Components[name]
	facts.Installed, facts.Changing, facts.Displaced = next, nil, nil
	next.Passed = true
	result := state.Installed
	if facts.Confirmed() && facts.Wanted != next.Version {
		result = state.WentBack
	}
	p.record(name, result, next, "")
	return p.passed(ctx, facts)
}

// change is the way from the installed version of a component to another one.
type change struct {
	next *state.Installation
	// old and saved are the files of both versions.
	old, saved component.Component
	affected   map[string]bool
	networks   []string
}

// plan works out a change and notes in the state that it has begun.
func (p *run) plan(ctx context.Context, name string, next *state.Installation) (change, error) {
	facts := p.state.Components[name]
	c := change{next: next}
	var err error
	if c.old, err = p.store.LoadVersion(name, facts.Installed); err != nil {
		return c, err
	}
	if c.saved, err = p.store.LoadVersion(name, next); err != nil {
		return c, err
	}
	c.affected = c.saved.Affected(c.old, next.Units, facts.Settings.RestartOn, filepath.Join(p.Paths.Quadlet, name))
	// After a failed check, also a service that did not change may be the one that is stuck.
	if facts.Installed != nil && !facts.Installed.Passed {
		for _, u := range next.Units {
			c.affected[u.Name] = true
		}
	}
	c.networks = changedNetworks(c.old, c.saved)
	if len(c.networks) > 0 {
		if err := p.noteDisplaced(ctx, name); err != nil {
			return c, err
		}
	}
	// Saved together with the failure when this is a rollback, so that a kill does not lose it.
	facts.Changing, facts.Recreate = next, false
	return c, p.save()
}

// replace carries out a change. It returns why the next version does not work, if that is so.
func (p *run) replace(ctx context.Context, name string, c change) (string, error) {
	facts := p.state.Components[name]
	if reason, err := p.restoreImages(ctx, c.saved, c.next); reason != "" || err != nil {
		return reason, err
	}
	if facts.Installed != nil {
		if err := p.retire(ctx, name, facts.Installed, *c.next, c.affected); err != nil {
			return "", err
		}
	}
	p.step("write files")
	if err := p.writeFiles(ctx, c.saved); err != nil {
		return "", err
	}
	reason, err := p.stopUnstable(ctx, facts.Installed, c.next.Units, c.affected)
	if err != nil {
		return "", err
	}
	if reason == "" && len(c.networks) > 0 {
		if reason, err = p.removeNetworks(ctx, c.old, facts.Installed, c.networks); err != nil {
			return "", err
		}
	}
	if err := p.Systemd.Reload(ctx); err != nil || reason != "" {
		return reason, err
	}
	if len(c.networks) > 0 {
		if reason, err := p.createNetworks(ctx, c, facts.Settings); reason != "" || err != nil {
			return reason, err
		}
	}
	return p.start(ctx, launch{c.next.Units, c.affected, facts.Settings, false, facts.Displaced})
}

// restoreImages downloads images that were deleted since the version was saved.
func (p *run) restoreImages(ctx context.Context, saved component.Component, next *state.Installation) (string, error) {
	images, err := saved.Unpinned().Images(p.wanted)
	if err != nil {
		return "", err
	}
	for _, image := range images {
		if err := p.download(ctx, image, next, next); err != nil {
			return fmt.Sprintf("image %s: %v", image.Reference, err), nil
		}
	}
	return "", nil
}

// passed records the first check of the installed version.
func (p *run) passed(ctx context.Context, facts *state.Component) error {
	installed := facts.Installed
	statuses, err := p.Systemd.Show(ctx, names(checked(installed.Units))...)
	if err != nil {
		return err
	}
	installed.Passed, installed.CheckedAt, installed.Boot = true, p.Now(), p.boot
	installed.Restarts = map[string]int{}
	for name, s := range statuses {
		installed.Restarts[name] = s.Restarts
	}
	facts.ForgetFailure()
	return p.save()
}

// fail handles a version that did not pass a check. It is the one being installed, or else the installed one.
func (p *run) fail(ctx context.Context, name, reason string) error {
	if ctx.Err() != nil {
		return ctx.Err() // the commands failed because the run was told to stop, so this says nothing about the version
	}
	facts := p.state.Components[name]
	if facts.Changing != nil {
		facts.Installed, facts.Changing = facts.Changing, nil
	}
	broken := facts.Installed
	broken.Passed = false
	if facts.Confirmed() && facts.Wanted != broken.Version {
		facts.Failure += "; rollback failed: " + reason
		facts.Displaced = nil
		p.record(name, state.RollbackFailed, broken, reason)
		return p.save()
	}
	facts.Failed, facts.Failure = broken.Version, reason
	p.record(name, state.Failed, broken, reason)
	if facts.Settings.Hold || facts.LastGood == nil || facts.Confirmed() {
		facts.Displaced = nil
		return p.save()
	}
	lastGood := *facts.LastGood
	return p.apply(ctx, name, &lastGood)
}
