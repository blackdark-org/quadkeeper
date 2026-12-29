package reconcile_test

import (
	"fmt"
	"slices"
	"testing"

	"github.com/blackdark-org/quadkeeper/internal/gitrepo"
	"github.com/blackdark-org/quadkeeper/internal/hosttest"
	"github.com/blackdark-org/quadkeeper/internal/reconcile"
	"github.com/blackdark-org/quadkeeper/internal/render"
)

func TestCheckRepository(t *testing.T) {
	t.Parallel()
	var tree gitrepo.Tree
	for path, text := range map[string]string{
		"hosts.toml":                             "[hosts.a.users.root]\ncomponents = [\"good\", \"bad\", \"net\"]\n[hosts.b.users.apps]\ncomponents = [\"good\", \"same\", \"gone\"]\n",
		"components/good/web.container":          container("app:1"),
		"components/good/checked.container":      container("app:1", "HealthCmd=x"),
		"components/good/tool.service":           "[Service]\nExecStart=/missing/tool\n",
		"components/good/avahi/http.service":     "<service-group/>\n",
		"components/good/sub/x.service.d/a.conf": "[Service]\n",
		"components/good/conf/app.conf":          "",
		"components/good/y.swap":                 "[Swap]\n",
		"components/bad/bad.container":           "[Container]\nNope=1\n",
		"components/net/a.container":             container("app:1", "HealthCmd=x", "Network=elsewhere.network"),
		"components/same/web.container":          container("app:1", "HealthCmd=x"),
	} {
		tree.Files = append(tree.Files, gitrepo.File{Path: path, Data: []byte(text)})
	}
	repository, err := render.Load(tree)
	if err != nil {
		t.Fatal(err)
	}
	h := hosttest.New(t)
	h.MissingPrograms = "/missing/"
	findings, err := reconcile.CheckRepository(t.Context(), repository, func(bool) reconcile.Quadlet { return h }, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range findings {
		got = append(got, fmt.Sprintf("%s %s %t %.45s", f.Instance, f.Component, f.IsWarning, f.Text))
	}
	want := []string{
		"a/root net true elsewhere.network is not in the repository; i",
		"a/root good true tool.service: Command /missing/tool is not ex",
		"a/root bad false bad.container: unsupported key 'Nope'",
		"a/root good true avahi/http.service is treated as a config fil",
		"a/root good true sub/x.service.d/a.conf is treated as a config",
		"a/root good true y.swap is treated as a config file; quadkeepe",
		"a/root good true web.container has no HealthCmd; unless its im",
		"b/apps gone false hosts.toml lists it, but components has no su",
		"b/apps good false web.container also exists in component same",
		"b/apps same false web.container also exists in component good",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
}
