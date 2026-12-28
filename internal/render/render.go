// Package render turns a repository into the components of one instance.
package render

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/gitrepo"
)

const (
	hostsFile      = "hosts.toml"
	valuesDir      = "values"
	secretsDir     = "secrets"
	componentsDir  = "components"
	settingsFile   = "component.toml"
	templateSuffix = ".gotmpl"
)

// Paths are the parts of a repository that quadkeeper reads.
var Paths = []string{hostsFile, valuesDir, secretsDir, componentsDir}

// Instance names a user on a host.
type Instance struct{ Host, User string }

func (i Instance) String() string { return i.Host + "/" + i.User }

var errIrregular = errors.New("symbolic links and submodules are not supported")

type Repository struct {
	files     map[string]gitrepo.File
	instances map[Instance][]string
}

func Load(tree gitrepo.Tree) (Repository, error) {
	r := Repository{files: map[string]gitrepo.File{}, instances: map[Instance][]string{}}
	for _, f := range tree.Files {
		r.files[f.Path] = f
	}
	for _, p := range []string{hostsFile, componentsDir, valuesDir, secretsDir} {
		if r.files[p].Irregular {
			return r, fmt.Errorf("%s: %w", p, errIrregular)
		}
	}
	file, ok := r.files[hostsFile]
	if !ok {
		return r, fmt.Errorf("the repository has no %s", hostsFile)
	}
	var content struct {
		Hosts map[string]struct {
			Users map[string]struct {
				Components []string `toml:"components"`
			} `toml:"users"`
		} `toml:"hosts"`
	}
	meta, err := toml.Decode(string(file.Data), &content)
	if err != nil {
		return r, fmt.Errorf("%s: %w", hostsFile, err)
	}
	if unknown := meta.Undecoded(); len(unknown) > 0 {
		return r, fmt.Errorf("%s: unknown key %s", hostsFile, unknown[0])
	}
	for host, h := range content.Hosts {
		for user, u := range h.Users {
			names := slices.Sorted(slices.Values(u.Components))
			for _, name := range names {
				if err := component.CheckName(name); err != nil {
					return r, fmt.Errorf("%s: %s/%s: %w", hostsFile, host, user, err)
				}
			}
			if unique := slices.Compact(slices.Clone(names)); len(unique) != len(names) {
				return r, fmt.Errorf("%s: %s/%s lists a component twice", hostsFile, host, user)
			}
			r.instances[Instance{host, user}] = names
		}
	}
	return r, nil
}

// Instances returns all instances the repository describes, in a fixed order.
func (r Repository) Instances() []Instance {
	return slices.SortedFunc(maps.Keys(r.instances), func(a, b Instance) int { return strings.Compare(a.String(), b.String()) })
}

// Components renders the components of an instance. Mistakes that concern one component end up in its Problem.
// read turns the content of a secrets file into plain YAML.
func (r Repository) Components(instance Instance, read func([]byte) ([]byte, error)) ([]component.Component, error) {
	names, ok := r.instances[instance]
	if !ok {
		return nil, fmt.Errorf("%s has no entry for user %s on host %s", hostsFile, instance.User, instance.Host)
	}
	data := r.data(instance, read)
	components := make([]component.Component, len(names))
	for i, name := range names {
		components[i] = r.component(name, data)
	}
	return components, nil
}

func (r Repository) component(name string, data data) component.Component {
	prefix := componentsDir + "/" + name + "/"
	var files []component.File
	problem := ""
	complain := func(p, reason string) {
		if problem == "" {
			problem = p + ": " + reason
		}
	}
	for _, full := range slices.Sorted(maps.Keys(r.files)) {
		p, ok := strings.CutPrefix(full, prefix)
		if !ok {
			continue
		}
		f := r.files[full]
		if f.Irregular {
			complain(p, errIrregular.Error())
			continue
		}
		rendered := component.File{Path: p, Exec: f.Exec, Data: f.Data}
		if target, isTemplate := strings.CutSuffix(p, templateSuffix); isTemplate {
			rendered.Path = target
			var err error
			if rendered.Data, err = data.render(target, string(f.Data)); err != nil {
				complain(p, err.Error())
			}
			if target == settingsFile {
				complain(p, "the settings of a component cannot be a template")
			}
			if _, exists := r.files[prefix+target]; exists {
				complain(p, "the component also has "+path.Base(target))
			}
		}
		files = append(files, rendered)
	}
	if files == nil && problem == "" {
		problem = fmt.Sprintf("%s lists it, but %s has no such component", hostsFile, componentsDir)
	}
	return component.New(name, files, problem, data.secret)
}

var errNoSecret = errors.New("not found in the secrets of this instance")
