package component

import "testing"

func TestImageOfSeveralContainers(t *testing.T) {
	c := Component{Files: []File{
		{Path: "a.container", Data: []byte("[Container]\nImage=b.example/app:1\nPull=never\n")},
		{Path: "app.image", Data: []byte("[Image]\nImage=b.example/app:1\nAuthFile=/auth.json\n")},
		{Path: "b.container", Data: []byte("[Container]\nImage=app.image\n")},
	}}
	images, err := c.Images(nil)
	if err != nil || len(images) != 1 || len(images[0].Containers) != 2 {
		t.Fatalf("got %+v, %v", images, err)
	}
	if images[0].Options.Last("Image", "AuthFile") != "/auth.json" || images[0].LocalOnly {
		t.Errorf("only the first container counts: %+v", images[0])
	}
}
