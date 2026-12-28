package reconcile

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

const pollInterval = 200 * time.Millisecond

// install returns why the component is not running its wanted version. An error means the run cannot go on.
func (p *run) install(ctx context.Context, c component.Component) (string, error) {
	facts := p.state.Components[c.Name]
	old, err := p.store.LoadVersion(c.Name, facts.Installed)
	if err != nil {
		return "", err
	}
	images, digests, reason := p.download(ctx, c, facts)
	if reason != "" {
		return reason, nil
	}
	pinned := c.Pinned(images, digests)
	next := &state.Installation{
		Version: facts.Wanted,
		Commit:  p.commit,
		Units:   p.units[c.Name],
		Images:  digests,
	}
	for _, f := range pinned.Files {
		next.Files = append(next.Files, f.Path)
	}

	interrupted := facts.Changing
	if err := p.store.Clean(c.Name, facts); err != nil {
		return "", err
	}
	if err := p.store.SaveVersion(next.Version, pinned); err != nil {
		return "", err
	}
	facts.Changing = next
	if err := p.store.Save(p.state); err != nil {
		return "", err
	}

	affected := pinned.Affected(old, next.Units, filepath.Join(p.Paths.Quadlet, c.Name))
	// An installed version that did not pass, or one that a run did not finish, may run anything.
	if interrupted != nil || facts.Installed == nil || !facts.Installed.Passed {
		for _, u := range next.Units {
			affected[u.Name] = true
		}
	}
	for _, previous := range []*state.Installation{interrupted, facts.Installed} {
		if previous == nil {
			continue
		}
		if err := p.retire(ctx, c.Name, previous, *next, affected); err != nil {
			return "", err
		}
	}
	if err := p.writeFiles(pinned); err != nil {
		return "", err
	}
	if err := p.Systemd.Reload(ctx); err != nil {
		return "", err
	}

	reason, err = p.start(ctx, next.Units, affected)
	if err != nil {
		return "", err
	}
	next.Passed = reason == ""
	facts.Installed, facts.Changing = next, nil
	if next.Passed {
		facts.LastGood, facts.Failed = next, ""
	} else {
		facts.Failed = next.Version
	}
	return reason, nil
}

// download makes all images available and returns the digest behind every tag.
func (p *run) download(ctx context.Context, c component.Component, facts *state.Component) (images []component.Image, digests map[string]string, reason string) {
	images, err := c.Images(p.wanted)
	if err != nil {
		return nil, nil, err.Error()
	}
	digests = map[string]string{}
	for _, image := range images {
		reference := image.Reference
		for _, known := range []*state.Installation{facts.LastGood, facts.Installed, facts.Changing} {
			if known != nil && known.Images[image.Reference] != "" {
				reference = known.Images[image.Reference]
			}
		}
		if err := p.makeAvailable(ctx, image, reference); err != nil {
			return nil, nil, fmt.Sprintf("image %s: %v", image.Reference, err)
		}
		if component.HasDigest(reference) {
			digests[image.Reference] = reference
			continue
		}
		digest, err := p.Podman.Digest(ctx, reference)
		if err != nil {
			return nil, nil, err.Error()
		}
		digests[image.Reference] = digest
	}
	return images, digests, ""
}

func (p *run) makeAvailable(ctx context.Context, image component.Image, reference string) error {
	if component.HasDigest(reference) || image.LocalOnly {
		exists, err := p.Podman.Exists(ctx, reference)
		if err != nil || exists {
			return err
		}
		if image.LocalOnly {
			return fmt.Errorf("it is not on the host and Pull=never forbids the download")
		}
	}
	return p.Podman.Pull(ctx, image, reference)
}

// start restarts the affected units, starts those that do not run, and waits for all of them.
func (p *run) start(ctx context.Context, units []component.Unit, affected map[string]bool) (string, error) {
	var names, enable, restart, start []string
	for _, u := range units {
		if u.Enable && affected[u.Name] {
			enable = append(enable, u.Name)
		}
		if u.Run {
			names = append(names, u.Name)
		}
	}
	if err := p.Systemd.Enable(ctx, enable...); err != nil {
		return err.Error(), nil
	}
	before, err := p.Systemd.Show(ctx, names...)
	if err != nil {
		return "", err
	}
	for _, name := range names {
		switch {
		case affected[name]:
			restart = append(restart, name)
		case before[name].Active != "active":
			start = append(start, name)
		}
	}
	if err := p.resetFailed(ctx, append(slices.Clone(restart), start...)); err != nil {
		return "", err
	}
	if err := p.Systemd.Restart(ctx, restart...); err != nil {
		return err.Error(), nil
	}
	if err := p.Systemd.Start(ctx, start...); err != nil {
		return err.Error(), nil
	}
	return p.waitUntilActive(ctx, names, append(restart, start...), before)
}

func (p *run) waitUntilActive(ctx context.Context, names, started []string, before map[string]host.UnitStatus) (string, error) {
	deadline := p.Now().Add(p.StartTimeout)
	for {
		now, err := p.Systemd.Show(ctx, names...)
		if err != nil {
			return "", err
		}
		waiting := ""
		for _, name := range slices.Sorted(maps.Keys(now)) {
			// Until the new process exists, systemd still describes the old one.
			isNew := !slices.Contains(started, name) || now[name].Invocation != before[name].Invocation
			switch s := now[name]; {
			case isNew && s.Active == "active":
			case s.Active == "failed" && (isNew || !s.Queued):
				return fmt.Sprintf("%s failed (%s)", name, s.Result), nil
			case s.Active == "inactive" && !s.Queued:
				return name + " did not keep running", nil
			default:
				waiting = name
			}
		}
		if waiting == "" {
			return "", nil
		}
		if !p.Now().Before(deadline) {
			return fmt.Sprintf("%s did not start within %s", waiting, p.StartTimeout), nil
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		p.Sleep(pollInterval)
	}
}
