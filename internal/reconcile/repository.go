package reconcile

import (
	"context"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/render"
)

// Finding is a mistake in a repository, or something that only may be one.
type Finding struct {
	Instance  string
	Component string
	IsWarning bool
	Text      string
}

// CheckRepository checks the components of all instances without a host. dir is a private directory for the check.
func CheckRepository(ctx context.Context, repo render.Repository, quadlet func(isRoot bool) Quadlet, dir string) ([]Finding, error) {
	var findings []Finding
	for _, instance := range repo.Instances() {
		add := func(name, text string, isWarning bool) {
			findings = append(findings, Finding{instance.String(), name, isWarning, text})
		}
		components, err := repo.Components(instance, render.Encrypted)
		if err != nil {
			return nil, err
		}
		var valid []component.Component
		for _, c := range components {
			if c.Problem != "" {
				add(c.Name, c.Problem, false)
			} else if reason := conflict(c, components); reason != "" {
				add(c.Name, reason, false)
			} else {
				valid = append(valid, c)
			}
		}
		check := checker{
			quadlet: quadlet(instance.User == "root"), dir: filepath.Join(dir, "staging"),
			warnMissing: func(name, text string) { add(name, text, true) },
		}
		for _, c := range valid {
			for _, name := range c.NamedResources() {
				if slices.ContainsFunc(components, func(other component.Component) bool { return other.HasQuadlet(name) }) {
					continue
				}
				add(c.Name, name+" is not in the repository; it has to exist on the host already", true)
				check.others = append(check.others, placeholder(name))
			}
		}
		units, rejected, err := check.check(ctx, valid, valid)
		if err != nil {
			return nil, err
		}
		for _, name := range slices.Sorted(maps.Keys(rejected)) {
			add(name, rejected[name], false)
		}
		for _, c := range valid {
			for _, u := range units[c.Name] {
				if u.Run && path.Ext(u.Source) == ".container" && !c.HasHealthcheck(u.Source, false) {
					add(c.Name, u.Source+" has no HealthCmd; unless its image has a healthcheck, quadkeeper only sees whether it keeps running", true)
				}
			}
		}
	}
	return findings, nil
}

// placeholder stands in for a network or volume that only the host has.
func placeholder(name string) component.File {
	if component.IsNetwork(name) {
		return component.File{Path: name, Data: []byte("[Network]\n")}
	}
	return component.File{Path: name, Data: []byte("[Volume]\n")}
}

var missingProgram = regexp.MustCompile(`: Command \S+ is not executable: `)

// splitMissingPrograms separates programs that do not exist on this machine from real problems.
func splitMissingPrograms(problem string) (missing []string, rest string) {
	var others []string
	for _, line := range strings.Split(problem, "; ") {
		if missingProgram.MatchString(line) {
			missing = append(missing, line)
		} else {
			others = append(others, line)
		}
	}
	return missing, strings.Join(others, "; ")
}
