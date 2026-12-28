package notify

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/blackdark-org/quadkeeper/internal/state"
)

var (
	ready    = state.Condition{Status: state.Ready}
	back     = state.Condition{Status: state.RolledBack, Commit: "0123456789abcdef", Reason: "web.service failed"}
	updated  = state.Change{Component: "db", Previous: &ready, Now: state.Condition{Status: state.Unconfirmed}}
	rolled   = state.Change{Component: "web", Previous: &ready, Now: back}
	broken   = state.Change{Component: "db", Previous: &ready, Now: state.Condition{Status: state.Ready, Problems: []string{"db.service is unhealthy"}}}
	failing  = state.Change{Now: state.Condition{Status: state.RunsFail, Reason: "a *b*\n`c` d", Problems: []string{" "}}}
	repaired = state.Change{Component: "web", Previous: &back, Now: ready}
)

func TestSend(t *testing.T) {
	for name, test := range map[string]struct {
		changes      []state.Change
		onlyProblems bool
		want         message
	}{
		"one change": {[]state.Change{updated}, false,
			message{Title: "🔄 nas (root): db unconfirmed", Body: "- 🔄 **db** unconfirmed (was ready)", Type: "info"}},
		"the worst comes first": {[]state.Change{updated, rolled, broken}, false,
			message{Title: "❌ nas (root): 3 changes", Type: "failure", Body: "- ❌ **db** does not work (was ready)\n  - `db.service is unhealthy`\n" +
				"- ⏪ **web** rolled back (was ready) · [`01234567`](https://github.com/me/services/commit/0123456789abcdef)\n  - `web.service failed`\n" +
				"- 🔄 **db** unconfirmed (was ready)"}},
		"only problems": {[]state.Change{updated, rolled}, true,
			message{Title: "⏪ nas (root): web rolled back", Type: "warning", Body: "- ⏪ **web** rolled back (was ready)\n  - `web.service failed`\n\n" +
				"Commit [`01234567`](https://github.com/me/services/commit/0123456789abcdef)"}},
		"recovery is not left out": {[]state.Change{repaired}, true,
			message{Title: "✅ nas (root): web ready", Body: "- ✅ **web** ready (was rolled back)", Type: "success"}},
		"text of other programs is not Markdown": {[]state.Change{failing}, false,
			message{Title: "❌ nas (root): runs fail", Body: "- ❌ runs fail\n  - `a *b* 'c' d`", Type: "failure"}},
		"nothing left": {[]state.Change{updated}, true, message{}},
	} {
		t.Run(name, func(t *testing.T) {
			var got message
			server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil || r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
					t.Errorf("%s with %q: %v", r.Method, r.Header.Get("Content-Type"), err)
				}
			}))
			defer server.Close()
			a := Apprise{URL: server.URL, Tag: "ops", OnlyProblems: test.onlyProblems, Sender: "nas (root)", Repository: "git@github.com:me/services.git"}
			if test.want.Title != "" {
				test.want.Tag, test.want.Format = "ops", "markdown"
			}
			if err := a.Send(t.Context(), test.changes); err != nil || got != test.want {
				t.Errorf("got %+v, %v\nwant %+v", got, err, test.want)
			}
		})
	}
}

func TestCommitPage(t *testing.T) {
	for repository, want := range map[string]string{
		"https://github.com/me/services":             "https://github.com/me/services/commit/c0ffee",
		"ssh://git@github.com/me/services.git":       "https://github.com/me/services/commit/c0ffee",
		"git@gitlab.com:group/sub/services.git":      "https://gitlab.com/group/sub/services/-/commit/c0ffee",
		"ssh://git@codeberg.org:22/me/services.git":  "https://codeberg.org/me/services/commit/c0ffee",
		"https://me:hunter2@github.com/me/services/": "https://github.com/me/services/commit/c0ffee",
		"ssh://git@git.example.org:2222/me/services": "",
		"git@GitHub.com:/me/services.git":            "https://github.com/me/services/commit/c0ffee",
		"file://github.com/me/services":              "",
		"https://github.com/me":                      "",
		"git@gitlab.com:2024/sub/services.git":       "https://gitlab.com/2024/sub/services/-/commit/c0ffee",
		"github.com/me/services":                     "",
		"/srv/git/services":                          "",
	} {
		if got := commitPage(repository, "c0ffee"); got != want {
			t.Errorf("%s: got %q, want %q", repository, got, want)
		}
	}
}

func TestSendFails(t *testing.T) {
	status := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
	file := filepath.Join(t.TempDir(), "url")
	if err := os.WriteFile(file, []byte(strings.Replace(server.URL, "://", "://me:hunter2@", 1)+"/notify/k3y\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := Apprise{URLFile: file}
	expect := func(problem string) error {
		err := a.Send(t.Context(), []state.Change{updated})
		if err == nil || !strings.Contains(err.Error(), problem) || strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "k3y") {
			t.Errorf("got %v, want %q", err, problem)
		}
		return err
	}
	for code, problem := range map[int]string{204: "no services", 424: "every service", 500: "500"} {
		status = code
		if err := expect(problem); errors.Is(err, ErrPartly) != (code == 424) {
			t.Errorf("%d: %v", code, err)
		}
	}
	server.Close()
	expect("refused")
	a = Apprise{URL: "http://me:hunter2@[k3y"}
	expect("not valid")
}
