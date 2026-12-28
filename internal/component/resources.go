package component

import (
	"path"
	"slices"
	"strings"
)

// ChangedResources returns the files of networks and volumes that differ from old. Podman cannot change one in place.
func (c Component) ChangedResources(old Component) []string {
	var changed []string
	for _, f := range c.Files {
		if ext := path.Ext(f.Path); ext != ".network" && ext != ".volume" || Classify(f.Path) != Quadlet {
			continue
		}
		if _, existed := old.File(f.Path); !existed {
			continue
		}
		if !slices.EqualFunc(c.withDropIns(f.Path), old.withDropIns(f.Path), func(a, b File) bool {
			return a.Path == b.Path && string(a.Data) == string(b.Data)
		}) {
			changed = append(changed, f.Path)
		}
	}
	return changed
}

func IsNetwork(file string) bool { return path.Ext(file) == ".network" }

// ResourceName returns what Podman calls the network or volume that a file describes.
func (c Component) ResourceName(file string) string {
	section, key := "Volume", "VolumeName"
	if IsNetwork(file) {
		section, key = "Network", "NetworkName"
	}
	if unit, err := c.quadlet(file); err == nil && unit.Last(section, key) != "" {
		return unit.Last(section, key)
	}
	return "systemd-" + strings.TrimSuffix(path.Base(file), path.Ext(file))
}

func (c Component) withDropIns(source string) []File {
	var files []File
	for _, f := range c.Files {
		if f.Path == source || path.Dir(f.Path) == source+".d" {
			files = append(files, f)
		}
	}
	return files
}
