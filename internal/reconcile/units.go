package reconcile

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/state"
)

// checker lets Podman and systemd check units without installing them.
type checker struct {
	quadlet Quadlet
	// dir is private to the checker and only exists during a check.
	dir string
	// others are Quadlet files that do not belong to a component but that components may refer to.
	others []component.File
	// warnMissing is told about programs that do not exist here. Without it they are a problem.
	warnMissing func(name, text string)
}

// othersDir is not a valid name for a component.
const othersDir = ".others"

// check looks at all of stage and reports the units of candidates, or why a candidate is rejected.
func (k checker) check(ctx context.Context, stage, candidates []component.Component) (units map[string][]component.Unit, rejected map[string]string, err error) {
	if err := os.RemoveAll(k.dir); err != nil {
		return nil, nil, err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(k.dir)) }()
	files, out := filepath.Join(k.dir, "files"), filepath.Join(k.dir, "units")
	if err := os.MkdirAll(out, 0o700); err != nil {
		return nil, nil, err
	}
	for _, c := range stage {
		visible := slices.DeleteFunc(slices.Clone(c.Files), func(f component.File) bool {
			return component.Classify(f.Path) == component.PodmanSecret
		})
		if err := state.WriteTemporary(filepath.Join(files, c.Name), visible); err != nil {
			return nil, nil, err
		}
	}
	others := slices.DeleteFunc(slices.Clone(k.others), func(f component.File) bool {
		return slices.ContainsFunc(stage, func(c component.Component) bool { return c.HasQuadlet(resourceOf(f.Path)) })
	})
	if err := state.WriteTemporary(filepath.Join(files, othersDir), others); err != nil {
		return nil, nil, err
	}
	generated, err := k.quadlet.Generate(ctx, files, out)
	if err != nil {
		return nil, nil, err
	}

	units, rejected = map[string][]component.Unit{}, map[string]string{}
	missing := map[string]string{}
	for _, c := range candidates {
		own, file := ownUnits(c, generated)
		if file != "" {
			missing[c.Name] = file
			continue
		}
		described, reason := describeUnits(c, own, generated)
		if reason != "" {
			rejected[c.Name] = reason
			continue
		}
		units[c.Name] = described
	}
	if len(missing) > 0 {
		problems, err := k.quadlet.Problems(ctx, files)
		if err != nil {
			return nil, nil, err
		}
		for name, file := range missing {
			reason := problems[path.Base(file)]
			if reason == "" {
				reason = "Podman does not accept this file"
			}
			rejected[name] = file + ": " + reason
		}
	}
	return units, rejected, k.verifyPlainUnits(ctx, stage, candidates, out, rejected)
}

// ownUnits picks the units generated from the files of c. missing is a file that Podman rejected.
func ownUnits(c component.Component, generated map[string]component.GeneratedUnit) (own component.Generated, missing string) {
	own = component.Generated{}
	for _, f := range c.Files {
		if component.Classify(f.Path) != component.Quadlet {
			continue
		}
		unit, ok := generated[c.Name+"/"+f.Path]
		if !ok {
			return nil, f.Path
		}
		own[f.Path] = unit
	}
	return own, ""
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
func (k checker) verifyPlainUnits(ctx context.Context, stage, candidates []component.Component, out string, rejected map[string]string) error {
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
	problems, err := k.quadlet.Verify(ctx, out, plain)
	if err != nil {
		return err
	}
	for _, c := range candidates {
		for _, f := range c.Files {
			problem, ok := problems[f.Path]
			if !ok || component.Classify(f.Path) != component.Plain {
				continue
			}
			if problem = k.withoutMissingPrograms(c, problem); problem != "" {
				rejected[c.Name] = f.Path + ": " + problem
			}
		}
	}
	return nil
}

var missingProgram = regexp.MustCompile(`: Command (\S+) is not executable: `)

// withoutMissingPrograms drops the lines of problem about programs that c brings along, because they are not installed
// yet. When warnMissing is set, it gets the lines about other programs.
func (k checker) withoutMissingPrograms(c component.Component, problem string) string {
	var rest []string
	for _, line := range strings.Split(problem, "; ") {
		missing := missingProgram.FindStringSubmatch(line)
		switch {
		case missing != nil && installs(c, missing[1]):
		case missing != nil && k.warnMissing != nil:
			k.warnMissing(c.Name, line)
		default:
			rest = append(rest, line)
		}
	}
	return strings.Join(rest, "; ")
}

// installs tells whether program is an executable file of c. It compares only the end of the path, because validate does
// not know the home directory of the user.
func installs(c component.Component, program string) bool {
	return slices.ContainsFunc(c.Files, func(f component.File) bool {
		return f.Exec && component.Classify(f.Path) == component.Config && strings.HasSuffix(program, "/quadkeeper/"+c.Name+"/"+f.Path)
	})
}

// strayDropIn finds a drop-in for a unit outside the component.
func strayDropIn(c component.Component, units []component.Unit) string {
	for _, f := range c.Files {
		kind, unit := component.Classify(f.Path), strings.TrimSuffix(path.Dir(f.Path), ".d")
		if kind != component.PlainDropIn && kind != component.QuadletDropIn {
			continue
		}
		if !slices.ContainsFunc(units, func(u component.Unit) bool {
			return kind == component.PlainDropIn && u.Name == unit || kind == component.QuadletDropIn && u.Source == unit
		}) {
			return f.Path
		}
	}
	return ""
}

// resourcesOfOthers reads the networks and volumes in the Quadlet directory of the user, except those of quadkeeper in own.
func resourcesOfOthers(own string) ([]component.File, error) {
	root := filepath.Dir(own)
	var files []component.File
	err := filepath.WalkDir(root, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return ignoreUnreadable(err)
		}
		if file == own {
			return filepath.SkipDir
		}
		relative, err := filepath.Rel(root, file)
		if err != nil || d.IsDir() || !component.IsResource(resourceOf(relative)) {
			return err
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return ignoreUnreadable(err)
		}
		files = append(files, component.File{Path: relative, Data: data})
		return nil
	})
	return files, err
}

// ignoreUnreadable keeps files that are not quadkeeper's from stopping a run.
func ignoreUnreadable(err error) error {
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		return nil
	}
	return err
}

// resourceOf returns the name of the Quadlet file that file is, or that it is a drop-in for.
func resourceOf(file string) string {
	if unit, ok := strings.CutSuffix(path.Base(path.Dir(file)), ".d"); ok && path.Ext(file) == ".conf" {
		return unit
	}
	return path.Base(file)
}
