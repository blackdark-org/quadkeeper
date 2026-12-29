package reconcile

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"

	"github.com/blackdark-org/quadkeeper/internal/component"
)

// validate returns why components cannot be installed, by name. The others get their units set in p.units.
func (p *run) validate(ctx context.Context, pending []component.Component) (map[string]string, error) {
	reasons := map[string]string{}
	installed := map[string]component.Component{}
	for name, facts := range p.state.Components {
		c, err := p.store.LoadVersion(name, facts.Installed)
		if err != nil {
			p.errs[name] = fmt.Errorf("component %s: %w", name, err)
		}
		installed[name] = c
	}
	// An error in one component does not stop the others, see each.
	checkEach := func(check func(c component.Component) (string, error)) error {
		for _, c := range pending {
			if p.errs[c.Name] != nil || reasons[c.Name] != "" {
				continue
			}
			reason, err := check(c)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				p.errs[c.Name] = fmt.Errorf("component %s: %w", c.Name, err)
			} else if reason != "" {
				reasons[c.Name] = reason
			}
		}
		return nil
	}
	if err := checkEach(func(c component.Component) (string, error) { return p.checkFiles(ctx, c, installed[c.Name]) }); err != nil {
		return nil, err
	}
	pending = slices.DeleteFunc(slices.Clone(pending), func(c component.Component) bool { return p.errs[c.Name] != nil })
	if err := p.checkTogether(ctx, pending, installed, reasons); err != nil {
		return nil, err
	}
	return reasons, checkEach(func(c component.Component) (string, error) { return p.foreignUnit(ctx, c, p.units[c.Name]) })
}

// checkTogether adds to reasons what Podman and systemd find wrong when all components are in place, and sets p.units.
// A rejected component stays as it is, so the others have to work with its installed version. That can reject more of
// them, for example one that uses a network only the new version has.
func (p *run) checkTogether(ctx context.Context, pending []component.Component, installed map[string]component.Component, reasons map[string]string) error {
	others, err := resourcesOfOthers(p.Paths.Quadlet)
	if err != nil {
		return err
	}
	check := checker{quadlet: p.Quadlet, dir: filepath.Join(p.Paths.Runtime, "staging"), others: others}
	for {
		var candidates, stage []component.Component
		for name := range p.state.Components {
			i := slices.IndexFunc(pending, func(c component.Component) bool { return c.Name == name })
			if _, rejected := reasons[name]; i < 0 || rejected {
				stage = append(stage, installed[name])
			} else {
				stage = append(stage, pending[i])
				candidates = append(candidates, pending[i])
			}
		}
		if len(candidates) == 0 {
			return nil
		}
		units, rejected, err := check.check(ctx, stage, candidates)
		if err != nil {
			return err
		}
		if len(rejected) == 0 {
			p.units = units
			return nil
		}
		maps.Copy(reasons, rejected)
	}
}

// checkFiles compares the files of c with the other components and with what is on the host.
func (p *run) checkFiles(ctx context.Context, c, installed component.Component) (string, error) {
	if c.Problem != "" {
		return c.Problem, nil
	}
	if reason, err := p.checkResources(ctx, c, installed); reason != "" || err != nil {
		return reason, err
	}
	if reason := conflict(c, p.wanted); reason != "" {
		return reason, nil
	}
	claims := component.Claims(c.Paths())
	for other, facts := range p.state.Components {
		if other == c.Name {
			continue
		}
		for _, installation := range facts.Owned() {
			for _, claim := range component.Claims(installation.Files) {
				if slices.Contains(claims, claim) {
					return claim + " still belongs to component " + other, nil
				}
			}
		}
	}
	file, err := p.foreignFile(ctx, c)
	if err != nil || file == "" {
		return "", err
	}
	return file + " already exists and was not installed by quadkeeper", nil
}

// conflict finds what does not fit together: names that are used twice, and dependencies that cannot work.
func conflict(c component.Component, all []component.Component) string {
	if reason := c.CheckDependencies(all); reason != "" {
		return reason
	}
	claims := component.Claims(c.Paths())
	slices.Sort(claims)
	for i := 1; i < len(claims); i++ {
		if claims[i] == claims[i-1] {
			return "the component has " + claims[i] + " twice"
		}
	}
	for _, other := range all {
		if other.Name == c.Name {
			continue
		}
		for _, claim := range component.Claims(other.Paths()) {
			if slices.Contains(claims, claim) {
				return claim + " also exists in component " + other.Name
			}
		}
	}
	return ""
}
