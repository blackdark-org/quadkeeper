package component

import (
	"strings"
	"testing"
)

func TestNamesThatLeadToAnotherDirectory(t *testing.T) {
	for name, test := range map[string]struct {
		path, text string
		isRefused  bool
	}{
		"service name":           {"a.container", "[Container]\nServiceName=../a\n", true},
		"alias":                  {"a.container", "[Install]\nAlias=b.service ../a.service\n", true},
		"default instance":       {"a.pod", "[Install]\nDefaultInstance=../a\n", true},
		"drop-in":                {"a.container.d/x.conf", "[Container]\nServiceName = ../a\n", true},
		"continued line":         {"a.container", "[Container]\nServiceName=\\\n../a\n", true},
		"comment in between":     {"a.container", "[Container]\nServiceName=\\\n# b\n../a\n", true},
		"other comment":          {"a.pod", "[Pod]\nServiceName=\\\n; b\n../a\n", true},
		"empty line":             {"a.volume", "[Volume]\nServiceName=\\\n\n../a\n", true},
		"key on two lines":       {"a.container", "[Container]\nService\\\nName=../a\n", true},
		"value on the next line": {"a.container", "[Container]\nServiceName\\\n=../a\n", true},
		"byte that is no text":   {"a.container", "[Container]\nServiceName\xa0=../a\n", true},
		"other kind of space":    {"a.container", "[Container]\n\u00a0ServiceName=../a\n", true},
		"only names":             {"a.container", "[Container]\nServiceName=a\nVolume=/a:/b\n[Install]\nAlias=b.service\nWantedBy=default.target\n", false},
	} {
		c := New("web", []File{{Path: test.path, Data: []byte(test.text)}}, "", nil)
		if got := strings.Contains(c.Problem, "not a path"); got != test.isRefused {
			t.Errorf("%s: %q", name, c.Problem)
		}
	}
}
