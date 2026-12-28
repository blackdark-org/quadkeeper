package reconcile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/state"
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
	pending = slices.DeleteFunc(slices.Clone(pending), func(c component.Component) bool { return p.errs[c.Name] != nil })
	for _, c := range pending {
		reason, err := p.checkFiles(c, installed[c.Name])
		if err != nil {
			return nil, err
		}
		if reason != "" {
			reasons[c.Name] = reason
		}
	}

	// A rejected component stays as it is, so the others have to work with its installed version.
	// That can reject more of them, for example one that uses a network only the new version has.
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
			return reasons, nil
		}
		rejected, err := p.checkUnits(ctx, stage, candidates)
		if err != nil {
			return nil, err
		}
		if len(rejected) == 0 {
			break
		}
		for name, reason := range rejected {
			reasons[name] = reason
		}
	}
	for _, c := range pending {
		if reasons[c.Name] != "" {
			continue
		}
		reason, err := p.foreignUnit(ctx, c, p.units[c.Name])
		if err != nil {
			return nil, err
		}
		if reason != "" {
			reasons[c.Name] = reason
		}
	}
	return reasons, nil
}

// checkFiles finds problems that need neither Podman nor systemd.
func (p *run) checkFiles(c, installed component.Component) (string, error) {
	if c.Problem != "" {
		return c.Problem, nil
	}
	if file := c.FixedResourceChanged(installed); file != "" {
		return file + " changed; Podman would have to recreate it, which is not supported yet", nil
	}
	names := c.UnitFiles()
	slices.Sort(names)
	if unique := slices.Compact(slices.Clone(names)); len(unique) != len(names) {
		return "two units have the same file name", nil
	}
	for _, other := range p.wanted {
		if other.Name == c.Name {
			continue
		}
		for _, name := range other.UnitFiles() {
			if slices.Contains(names, name) {
				return name + " also exists in component " + other.Name, nil
			}
		}
	}
	for other, facts := range p.state.Components {
		if other == c.Name {
			continue
		}
		for _, installation := range facts.Owned() {
			for _, u := range installation.Units {
				if slices.Contains(names, path.Base(u.Source)) {
					return path.Base(u.Source) + " still belongs to component " + other, nil
				}
			}
		}
	}
	file, err := p.foreignFile(c)
	if err != nil || file == "" {
		return "", err
	}
	return file + " already exists and was not installed by quadkeeper", nil
}

// checkUnits lets Podman and systemd check stage and reports problems of candidates.
func (p *run) checkUnits(ctx context.Context, stage, candidates []component.Component) (_ map[string]string, err error) {
	root := filepath.Join(p.Paths.Runtime, "staging")
	if err := os.RemoveAll(root); err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(root)) }()
	files, out := filepath.Join(root, "files"), filepath.Join(root, "units")
	if err := os.MkdirAll(out, 0o700); err != nil {
		return nil, err
	}
	for _, c := range stage {
		if err := state.WriteTemporary(filepath.Join(files, c.Name), c.Files); err != nil {
			return nil, err
		}
	}
	generated, err := p.Quadlet.Generate(ctx, files, out)
	if err != nil {
		return nil, err
	}

	rejected := map[string]string{}
	missing := map[string]string{}
	p.units = map[string][]component.Unit{}
	for _, c := range candidates {
		own := component.Generated{}
		for _, f := range c.Files {
			if component.Classify(f.Path) != component.Quadlet {
				continue
			}
			unit, ok := generated[c.Name+"/"+f.Path]
			if !ok {
				missing[c.Name] = f.Path
				break
			}
			own[f.Path] = unit
		}
		if missing[c.Name] != "" {
			continue
		}
		units, reason := describeUnits(c, own, generated)
		if reason != "" {
			rejected[c.Name] = reason
			continue
		}
		p.units[c.Name] = units
	}
	if len(missing) > 0 {
		problems, err := p.Quadlet.Problems(ctx, files)
		if err != nil {
			return nil, err
		}
		for name, file := range missing {
			reason := problems[path.Base(file)]
			if reason == "" {
				reason = "Podman does not accept this file"
			}
			rejected[name] = file + ": " + reason
		}
	}
	return rejected, p.verifyPlainUnits(ctx, stage, candidates, out, rejected)
}

func describeUnits(c component.Component, own component.Generated, all map[string]component.GeneratedUnit) ([]component.Unit, string) {
	units, err := c.Units(own)
	if err != nil {
		return nil, err.Error()
	}
	for _, u := range units {
		for source, other := range all {
			if other.Name == u.Name && source != c.Name+"/"+u.Source {
				return nil, u.Source + ": " + source + " creates a unit of the same name"
			}
		}
	}
	if dropIn := strayDropIn(c, units); dropIn != "" {
		return nil, dropIn + ": the component has no such unit"
	}
	return units, ""
}

// verifyPlainUnits adds problems of candidates to rejected. The units go next to the generated ones, which they may refer to.
func (p *run) verifyPlainUnits(ctx context.Context, stage, candidates []component.Component, out string, rejected map[string]string) error {
	for _, c := range stage {
		if _, isRejected := rejected[c.Name]; isRejected {
			continue
		}
		for _, f := range c.Files {
			if kind := component.Classify(f.Path); kind != component.Plain && kind != component.PlainDropIn {
				continue
			}
			if err := state.WriteTemporary(out, []component.File{f}); err != nil {
				return err
			}
		}
	}
	var plain []string
	for _, c := range candidates {
		for _, f := range c.Files {
			if _, isRejected := rejected[c.Name]; !isRejected && component.Classify(f.Path) == component.Plain {
				plain = append(plain, f.Path)
			}
		}
	}
	problems, err := p.Quadlet.Verify(ctx, out, plain)
	if err != nil {
		return err
	}
	for _, c := range candidates {
		for _, f := range c.Files {
			if problem, ok := problems[f.Path]; ok && component.Classify(f.Path) == component.Plain {
				rejected[c.Name] = f.Path + ": " + problem
			}
		}
	}
	return nil
}

// strayDropIn finds a systemd drop-in for a unit outside the component.
func strayDropIn(c component.Component, units []component.Unit) string {
	for _, f := range c.Files {
		if component.Classify(f.Path) != component.PlainDropIn {
			continue
		}
		unit := strings.TrimSuffix(path.Dir(f.Path), ".d")
		if !slices.ContainsFunc(units, func(u component.Unit) bool { return u.Name == unit }) {
			return f.Path
		}
	}
	return ""
}
