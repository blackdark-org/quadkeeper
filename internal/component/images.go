package component

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/blackdark-org/quadkeeper/internal/unitfile"
)

// Image is an image that a container of the component runs.
type Image struct {
	// Reference is what the unit names, with a tag or a digest.
	Reference string
	// Options are the entries of the .image files that say how to download it.
	Options unitfile.File
	// Containers are the paths of the .container files that use it.
	Containers []string
	// LocalOnly is set when all of them forbid downloads.
	LocalOnly bool
}

func (i Image) UsedBy(container string) bool { return slices.Contains(i.Containers, container) }

// Images lists the images of all containers. all holds every component, because an .image file may belong to another one.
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

// HasHealthcheck tells whether Podman checks the container that source defines.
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

// Pinned returns the component with a drop-in for each container that does not name its image by digest itself.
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

// Unpinned undoes Pinned, so that Images returns what the units name.
func (c Component) Unpinned() Component {
	c.Files = slices.DeleteFunc(slices.Clone(c.Files), func(f File) bool { return path.Base(f.Path) == pinFile })
	return c
}
