package render

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/gitrepo"
)

const hosts = "[hosts.one.users.apps]\ncomponents = [\"web\"]\n[hosts.one.users.root]\ncomponents = []\n"

func load(t *testing.T, files map[string]string) Repository {
	t.Helper()
	var tree gitrepo.Tree
	for p, text := range files {
		tree.Files = append(tree.Files, gitrepo.File{Path: p, Data: []byte(text), Irregular: text == "link"})
	}
	r, err := Load(tree)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func plain(text []byte) ([]byte, error) { return text, nil }

// web renders the only component of one/apps.
func web(t *testing.T, files map[string]string, read func([]byte) ([]byte, error)) component.Component {
	t.Helper()
	files["hosts.toml"] = hosts
	components, err := load(t, files).Components(Instance{"one", "apps"}, read)
	if err != nil || len(components) != 1 {
		t.Fatalf("got %+v, %v", components, err)
	}
	return components[0]
}

func TestTemplatesGetTheMostSpecificValue(t *testing.T) {
	c := web(t, map[string]string{
		"values/shared.toml":                "a = 1\nb = 1\nc = 1\n[t]\nx = 1\ny = 1\nlist = [1, 2]\n",
		"values/one.toml":                   "b = 2\nc = 2\n[t]\ny = 2\nlist = [3]\n",
		"values/one.apps.toml":              "c = 3\n",
		"values/one.root.toml":              "c = \"root\"\n",
		"values/two.toml":                   "c = \"two\"\n",
		"secrets/shared.yaml":               "db: {user: u, password: p}\n",
		"secrets/one.yaml":                  "db: {password: q}\n",
		"components/web/app.env.gotmpl":     "{{.values.a}}{{.values.b}}{{.values.c}} {{.values.t.x}}{{.values.t.y}} {{join \",\" .values.t.list}} {{json .values.t.list}} {{.secrets.db.user}}{{.secrets.db.password}} {{.host}}/{{.user}}",
		"components/web/web.container":      "Label={{ stays }}",
		"components/web/x.timer.d/a.conf":   "",
		"components/other/broken.container": "link",
	}, plain)
	if c.Problem != "" || len(c.Files) != 3 {
		t.Fatalf("got %+v", c)
	}
	if got, _ := c.File("app.env"); string(got.Data) != "123 12 3 [3] uq one/apps" {
		t.Errorf("got %q", got.Data)
	}
	if got, _ := c.File("web.container"); string(got.Data) != "Label={{ stays }}" {
		t.Errorf("a file that is not a template became %q", got.Data)
	}
}

func TestProblemsOfAComponent(t *testing.T) {
	failing := func([]byte) ([]byte, error) { return nil, errors.New("no key") }
	for name, test := range map[string]struct {
		files map[string]string
		read  func([]byte) ([]byte, error)
		want  string
	}{
		"missing value":            {map[string]string{"a.env.gotmpl": "{{.values.nope}}"}, plain, `no entry for key "nope"`},
		"missing value with index": {map[string]string{"a.env.gotmpl": `{{index .values "nope"}}`}, plain, "a value is missing"},
		"missing secret":           {map[string]string{"a.env.gotmpl": "{{.secrets.nope}}"}, plain, `no entry for key "nope"`},
		"broken template":          {map[string]string{"a.env.gotmpl": "{{"}, plain, "a.env.gotmpl: template"},
		"secret in a unit":         {map[string]string{"a.container.gotmpl": "{{.secrets.key}}"}, plain, "unit files cannot use secrets"},
		"secret in a drop-in":      {map[string]string{"a.container.d/x.conf.gotmpl": "{{.secrets.key}}"}, plain, "unit files cannot use secrets"},
		"secrets not readable":     {map[string]string{"a.env.gotmpl": "{{.secrets.key}}"}, failing, "secrets/shared.yaml: no key"},
		"podman secret unreadable": {map[string]string{"component.toml": "podman_secrets = {a = \"key\"}"}, failing, "secrets/shared.yaml: no key"},
		"unreadable but not used":  {map[string]string{"a.env": ""}, failing, ""},
		"unknown podman secret":    {map[string]string{"component.toml": "podman_secrets = {a = \"key.nope\"}"}, plain, "key.nope: not found"},
		"podman secret is a table": {map[string]string{"component.toml": "podman_secrets = {a = \"table\"}"}, plain, "not a single value"},
		"empty podman secret":      {map[string]string{"component.toml": "podman_secrets = {a = \"empty\"}"}, plain, "0 bytes"},
		"template and plain file":  {map[string]string{"a.env.gotmpl": "", "a.env": ""}, plain, "also has a.env"},
		"file and directory":       {map[string]string{"a.gotmpl": "", "a/b": ""}, plain, "also has a directory"},
		"template for settings":    {map[string]string{"component.toml.gotmpl": ""}, plain, "cannot be a template"},
		"symbolic link":            {map[string]string{"a": "link"}, plain, "a: symbolic links"},
		"link instead of values":   {map[string]string{"../../values/shared.toml": "link", "a.env.gotmpl": "{{.values.a}}"}, plain, "values/shared.toml: symbolic links"},
		"path that leads out":      {map[string]string{"../../components/web/../x": ""}, plain, "leads out"},
		"no files":                 {map[string]string{}, plain, "no such component"},
		"name of a temporary file": {map[string]string{"conf/.quadkeeper-x/a": ""}, plain, "reserved"},
		"reserved name":            {map[string]string{".podman-secrets/x": ""}, plain, "reserved"},
		"restart_on without file":  {map[string]string{"a.container": "", "component.toml": "[restart_on]\n\"a.container\" = [\"nope\"]"}, plain, "no file nope"},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"secrets/shared.yaml": "key: value\ntable: {a: b}\nempty: ''\n"}
			for p, text := range test.files {
				if outside, ok := strings.CutPrefix(p, "../../"); ok {
					files[outside] = text
				} else {
					files["components/web/"+p] = text
				}
			}
			if got := web(t, files, test.read).Problem; !strings.Contains(got, test.want) || (got == "") != (test.want == "") {
				t.Errorf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestInstances(t *testing.T) {
	r := load(t, map[string]string{"hosts.toml": hosts})
	if got := r.Instances(); len(got) != 2 || got[0].String() != "one/apps" || got[1].String() != "one/root" {
		t.Errorf("got %v", got)
	}
	if got, err := r.Components(Instance{"one", "root"}, plain); err != nil || len(got) != 0 {
		t.Errorf("got %v, %v", got, err)
	}
	if _, err := r.Components(Instance{"two", "apps"}, plain); err == nil {
		t.Error("an unknown host was accepted")
	}
	for _, text := range []string{"", "[host.x]", "[hosts.a.users.b]\ncomponents = [\"x\", \"x\"]", "[hosts.a.users.b]\nnope = 1"} {
		if _, err := Load(gitrepo.Tree{Files: []gitrepo.File{{Path: "hosts.toml", Data: []byte(text)}}}); (err == nil) != (text == "") {
			t.Errorf("%q: %v", text, err)
		}
	}
	if _, err := Load(gitrepo.Tree{}); err == nil {
		t.Error("a repository without hosts.toml was accepted")
	}
}

// The key in testdata protects nothing but the file next to it.
func TestSOPS(t *testing.T) {
	encrypted, err := os.ReadFile("testdata/secrets.yaml")
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"secrets/shared.yaml": string(encrypted), "components/web/a.env.gotmpl": "{{.secrets.paperless.db_password}} {{.secrets.paperless.port}}"}

	t.Setenv("SOPS_AGE_KEY_FILE", "testdata/age.key")
	if got, _ := web(t, files, Decrypt).File("a.env"); string(got.Data) != "hunter2-secret 5432" {
		t.Errorf("got %q", got.Data)
	}
	files["secrets/shared.yaml"] = strings.Replace(string(encrypted), "A4+1eg==", "A4+1ef==", 1)
	if got := web(t, files, Decrypt).Problem; !strings.Contains(got, "secrets/shared.yaml") {
		t.Errorf("a file that someone changed was accepted: %q", got)
	}
	for name, change := range map[string][2]string{
		"entry renamed":     {"port:", "door:"},
		"plain value added": {"sops:", "added: hunter2-plain\nsops:"},
		"type changed":      {"type:str]", "type:int]"},
	} {
		files["secrets/shared.yaml"] = strings.Replace(string(encrypted), change[0], change[1], 1)
		if got := web(t, files, Decrypt).Problem; got != "a.env.gotmpl: secrets/shared.yaml: the file is damaged or was changed without SOPS" {
			t.Errorf("%s: %q", name, got)
		}
	}

	files["secrets/shared.yaml"] = string(encrypted)
	if got, _ := web(t, files, Encrypted).File("a.env"); !strings.HasPrefix(string(got.Data), "ENC[") {
		t.Errorf("got %q", got.Data)
	}
	t.Setenv("SOPS_AGE_KEY_FILE", "testdata/nope")
	if got := web(t, files, Decrypt).Problem; !strings.Contains(got, "data key") {
		t.Errorf("a missing key is not explained: %q", got)
	}
	files["secrets/shared.yaml"] = "paperless: {db_password: visible}\n"
	if got := web(t, files, Decrypt).Problem; !strings.Contains(got, "not encrypted") {
		t.Errorf("got %q", got)
	}
	if got := web(t, files, Encrypted).Problem; !strings.Contains(got, "not encrypted") {
		t.Errorf("got %q", got)
	}
}

func TestErrorsDoNotQuoteSecrets(t *testing.T) {
	const secret = "hunter2"
	for name, test := range map[string]struct{ secrets, template string }{
		"not a table":        {secret, "{{.secrets.a}}"},
		"list as a table":    {"a: [" + secret + "]", "{{.secrets.a.b}}"},
		"text as a table":    {"a: " + secret, "{{.secrets.a.b}}"},
		"text as an index":   {"a: " + secret, `{{index .secrets.a "x"}}`},
		"wrong function":     {"a: " + secret, `{{join "," .secrets.a}}`},
		"used as a key":      {"a: " + secret, `{{(index .values .secrets.a).x}}`},
		"compared to a map":  {"a: " + secret, `{{lt .secrets.a .values}}`},
		"text as a list":     {"a: " + secret, "{{range .secrets.a}}{{end}}"},
		"text like an error": {"a: " + secret, `{{range (printf "%s: map has no entry for key %q" .secrets.a "x")}}{{end}}`},
		"list as a value":    {"a: [" + secret + "]", "{{if eq .secrets.a .secrets.a}}{{end}}"},
	} {
		c := web(t, map[string]string{"secrets/shared.yaml": test.secrets, "components/web/a.env.gotmpl": test.template}, plain)
		if c.Problem == "" || strings.Contains(c.Problem, secret) {
			t.Errorf("%s: %q", name, c.Problem)
		}
	}
}

func TestRepositoryThatCannotBeUsed(t *testing.T) {
	for name, test := range map[string]struct {
		files  map[string]string
		reason string
	}{
		"component outside":     {map[string]string{"hosts.toml": "[hosts.one.users.apps]\ncomponents = [\"../../x\"]\n"}, "../../x"},
		"parent directory":      {map[string]string{"hosts.toml": "[hosts.one.users.apps]\ncomponents = [\"..\"]\n"}, "component name"},
		"name of a drop-in":     {map[string]string{"hosts.toml": "[hosts.one.users.apps]\ncomponents = [\"a.container.d\"]\n"}, "component name"},
		"link instead of hosts": {map[string]string{"hosts.toml": "link"}, "symbolic links"},
		"link to values":        {map[string]string{"hosts.toml": "", "values": "link"}, "values: symbolic links"},
	} {
		t.Run(name, func(t *testing.T) {
			var tree gitrepo.Tree
			for p, text := range test.files {
				tree.Files = append(tree.Files, gitrepo.File{Path: p, Data: []byte(text), Irregular: text == "link"})
			}
			if _, err := Load(tree); err == nil || !strings.Contains(err.Error(), test.reason) {
				t.Errorf("got %v, want %q", err, test.reason)
			}
		})
	}
}
