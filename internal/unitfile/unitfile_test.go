package unitfile

import (
	"reflect"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	got, err := Parse([]byte("# comment\n[Container]\nImage = a:1\nExec=run \\\n# skipped\n  --flag\n\n[Service]\nType=\nEnvironment=A=b\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := File{{"Container", "Image", "a:1"}, {"Container", "Exec", "run  --flag"}, {"Service", "Type", ""}, {"Service", "Environment", "A=b"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestParseAcceptsLinesLongerThan2048Bytes(t *testing.T) {
	long := strings.Repeat("x", 5000)
	got, err := Parse([]byte("[Service]\nExecStart=" + long))
	if err != nil || got.Last("Service", "ExecStart") != long {
		t.Errorf("long line was not kept: %v", err)
	}
}

func TestParseRejects(t *testing.T) {
	for _, input := range []string{"Image=a", "[Container\nImage=a", "[Container]\nImage"} {
		if _, err := Parse([]byte(input)); err == nil {
			t.Errorf("%q was accepted", input)
		}
	}
}

func TestLastValueWins(t *testing.T) {
	f := File{{"Service", "Type", "simple"}, {"Unit", "Type", "x"}, {"Service", "Type", "oneshot"}}
	if got := f.Last("Service", "Type"); got != "oneshot" {
		t.Errorf("got %q", got)
	}
}
