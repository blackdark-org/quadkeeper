package host

import (
	"reflect"
	"slices"
	"testing"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/unitfile"
)

// The inputs are output of Podman 5.8.11 and systemd 259.

func TestParseShow(t *testing.T) {
	text := `LoadState=loaded
ActiveState=deactivating
SubState=stop-sigterm
NRestarts=3
Job=412
UnitFileState=disabled
FragmentPath=/run/systemd/generator/web.service
SourcePath=/etc/containers/systemd/quadkeeper/web/web.container
InvocationID=5a1f
Result=success

LoadState=not-found
ActiveState=inactive
SubState=dead
FragmentPath=
SourcePath=
InvocationID=
`
	got, err := parseShow(text, []string{"web.service", "nope.service"})
	want := map[string]UnitStatus{
		"web.service": {Load: "loaded", Active: "deactivating", Sub: "stop-sigterm", Result: "success", Invocation: "5a1f", Restarts: 3, Queued: true, Disabled: true,
			File: "/etc/containers/systemd/quadkeeper/web/web.container"},
		"nope.service": {Load: "not-found", Active: "inactive", Sub: "dead"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, err)
	}
	if _, err := parseShow(text, []string{"web.service"}); err == nil {
		t.Error("a missing block was not noticed")
	}
}

func TestParseProblems(t *testing.T) {
	stderr := `quadlet-generator[180]: Loading source unit file /tmp/s/a/bad.container
quadlet-generator[180]: Warning: i.image specifies the image "q/x" which not a fully qualified image name.
quadlet-generator[180]: converting "bad.container": unsupported key 'Imagee' in group 'Container' in /tmp/s/a/bad.container
quadlet-generator[180]: processing encountered some errors`
	want := map[string]string{"bad.container": "unsupported key 'Imagee' in group 'Container' in a/bad.container"}
	if got := parseProblems(stderr, "/tmp/s"); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
}

func TestUnitOutside(t *testing.T) {
	const inside = "---web.service---\n[Service]\nExecStart=/usr/bin/podman run --- /x ---\n\n---/db.service---\n"
	for name, isOutside := range map[string]bool{"a.service": false, "../../x.service": true, "/../x.service": true, "sub/x.service": true} {
		want := ""
		if isOutside {
			want = name
		}
		if got := unitOutside("/run/units", inside+"---"+name+"---\n"); got != want {
			t.Errorf("%s: got %q", name, got)
		}
	}
}

func TestMatchDigest(t *testing.T) {
	tests := map[string]struct {
		reference string
		digests   []string
		want      string
	}{
		"registry with port":  {"localhost:5000/app:1", []string{"localhost:5000/app@sha256:a"}, "localhost:5000/app@sha256:a"},
		"no tag":              {"localhost:5000/app", []string{"localhost:5000/app@sha256:a"}, "localhost:5000/app@sha256:a"},
		"short name":          {"alpine:3", []string{"docker.io/library/alpine@sha256:a"}, "docker.io/library/alpine@sha256:a"},
		"several names":       {"b.example/app:1", []string{"a.example/app@sha256:a", "b.example/app@sha256:b", "b.example/app@sha256:a"}, "b.example/app@sha256:a"},
		"similar name":        {"b.example/app:1", []string{"b.example/myapp@sha256:a"}, ""},
		"image has no digest": {"b.example/app:1", nil, ""},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := matchDigest(test.reference, "sha256:a", test.digests)
			if got != test.want || (err != nil) != (test.want == "") {
				t.Errorf("got %q, %v", got, err)
			}
		})
	}
}

func TestPullArguments(t *testing.T) {
	image := component.Image{Options: unitfile.File{
		{Section: "Image", Key: "Image", Value: "b.example/app:1"},
		{Section: "Image", Key: "AuthFile", Value: "%h/auth.json"},
		{Section: "Image", Key: "Creds", Value: "me:100%%h"},
	}}
	got := Podman{Home: "/home/apps"}.pullArguments(image, "b.example/app:1")
	if want := []string{"pull", "--quiet", "--authfile=/home/apps/auth.json", "--creds=me:100%h", "--", "b.example/app:1"}; !slices.Equal(got, want) {
		t.Errorf("got %q", got)
	}
}

func TestParseHealth(t *testing.T) {
	text := `[
  {"Labels": {"PODMAN_SYSTEMD_UNIT": "a.service"}, "State": "running", "Status": "Up 4 seconds"},
  {"Labels": {"PODMAN_SYSTEMD_UNIT": "b.service"}, "State": "running", "Status": "Up 4 seconds (healthy)"},
  {"Labels": {"PODMAN_SYSTEMD_UNIT": "c.service"}, "State": "running", "Status": "Up 2 minutes (unhealthy)"},
  {"Labels": {"PODMAN_SYSTEMD_UNIT": "d.service"}, "State": "running", "Status": "Up Less than a second (starting)"}
]`
	got, err := parseHealth(text)
	want := map[string]Health{"b.service": Healthy, "c.service": Unhealthy, "d.service": Starting}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestParseSecrets(t *testing.T) {
	text := `[
  {"ID": "1", "Spec": {"Name": "own", "Driver": {"Name": "file"}, "Labels": {"quadkeeper.component": "web", "quadkeeper.hash": "ab"}}},
  {"ID": "2", "Spec": {"Name": "foreign", "Driver": {"Name": "file"}, "Labels": {}}}
]`
	got, err := parseSecrets(text)
	want := map[string]Secret{"own": {Component: "web", Hash: "ab"}, "foreign": {}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestParseImage(t *testing.T) {
	const names = `"Digest": "sha256:a", "RepoDigests": ["b.example/app@sha256:a"]`
	for text, want := range map[string]Image{
		`[{` + names + `}]`: {ReferenceByDigest: "b.example/app@sha256:a"},
		`[{` + names + `, "Healthcheck": {"Test": ["CMD-SHELL", "true"], "Interval": 30000000000}}]`: {ReferenceByDigest: "b.example/app@sha256:a", Healthcheck: true},
		`[{` + names + `, "Healthcheck": {"Test": ["NONE"]}}]`:                                       {ReferenceByDigest: "b.example/app@sha256:a"},
	} {
		if got, err := parseImage(text, "b.example/app:1"); err != nil || got != want {
			t.Errorf("%s: got %+v, %v", text, got, err)
		}
	}
	if got, err := parseImage(`[{"Digest": "sha256:other"}]`, "b.example/app@sha256:a"); err != nil || got.ReferenceByDigest != "b.example/app@sha256:a" {
		t.Errorf("a digest was replaced: %+v, %v", got, err)
	}
}
