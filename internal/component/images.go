package component

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/blackdark-org/quadkeeper/internal/unitfile"
)

type Image struct {
	Reference  string
	Options    unitfile.File
	Containers []string
	LocalOnly  bool
}

func (i Image) UsedBy(container string) bool { return slices.Contains(i.Containers, container) }

func (c Component) Images(all []Component) ([]Image, error) {
	var images []Image
	for _, f := range c.Files {
		if Classify(f.Path) != Quadlet || path.Ext(f.Path) != ".container" {
			continue
		}
		unit, err := c.quadlet(f.Path)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Path, err)
		}
		image := Image{Reference: unit.Last("Container", "Image"), LocalOnly: unit.Last("Container", "Pull") == "never"}
		if strings.HasSuffix(image.Reference, ".image") {
			image.Options = findImageFile(image.Reference, append([]Component{c}, all...))
			image.Reference = image.Options.Last("Image", "Image")
		}
		if image.Reference == "" {
			continue
		}
		i := slices.IndexFunc(images, func(other Image) bool { return other.Reference == image.Reference })
		if i < 0 {
			images = append(images, image)
			i = len(images) - 1
		} else {
			images[i].Options = slices.Concat(images[i].Options, image.Options)
			images[i].LocalOnly = images[i].LocalOnly && image.LocalOnly
		}
		images[i].Containers = append(images[i].Containers, f.Path)
	}
	return images, nil
}

func findImageFile(name string, components []Component) unitfile.File {
	for _, c := range components {
		for _, f := range c.Files {
			if Classify(f.Path) == Quadlet && path.Base(f.Path) == name {
				if unit, err := c.quadlet(f.Path); err == nil {
					return unit
				}
			}
		}
	}
	return nil
}

func (c Component) quadlet(source string) (unitfile.File, error) {
	f, _ := c.File(source)
	return c.merge(f.Data, source+".d")
}

func (c Component) HasHealthcheck(source string, inImage bool) bool {
	unit, err := c.quadlet(source)
	if err != nil {
		return false
	}
	switch command := unit.Last("Container", "HealthCmd"); command {
	case "":
		return inImage
	case "none":
		return false
	default:
		return true
	}
}

func HasDigest(reference string) bool { return strings.Contains(reference, "@") }

func (c Component) Pinned(images []Image, digests map[string]string) Component {
	files := slices.Clone(c.Files)
	for _, image := range images {
		for _, container := range image.Containers {
			if unit, err := c.quadlet(container); err == nil && HasDigest(unit.Last("Container", "Image")) {
				continue
			}
			files = append(files, File{
				Path: container + ".d/" + pinFile,
				Data: []byte("[Container]\nImage=" + digests[image.Reference] + "\n"),
			})
		}
	}
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	c.Files = files
	return c
}

func (c Component) Unpinned() Component {
	c.Files = slices.DeleteFunc(slices.Clone(c.Files), func(f File) bool { return path.Base(f.Path) == pinFile })
	return c
}
