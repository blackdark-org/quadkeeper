package host

import (
	"reflect"
	"testing"
)

// The inputs are output of Podman 5.8.11 and systemd 259.

func TestParseShow(t *testing.T) {
	text := `LoadState=loaded
ActiveState=deactivating
SubState=stop-sigterm
Job=412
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
		"web.service": {Load: "loaded", Active: "deactivating", Sub: "stop-sigterm", Result: "success", Invocation: "5a1f", Queued: true,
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
