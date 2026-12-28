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
	repaired = state.Change{Component: "web", Previous: &back, Now: ready}
)

func TestSend(t *testing.T) {
	for name, test := range map[string]struct {
		changes      []state.Change
		onlyProblems bool
		want         string
	}{
		"one change": {[]state.Change{updated}, false,
			`{"title":"nas (root): db unconfirmed","body":"db: unconfirmed (was ready)","type":"info","tag":"ops"}`},
		"the worst decides": {[]state.Change{rolled, updated}, false,
			`{"title":"nas (root): 2 changes","body":"web: rolled back (was ready), commit 01234567\n  web.service failed\ndb: unconfirmed (was ready)","type":"warning","tag":"ops"}`},
		"only problems": {[]state.Change{updated, rolled}, true,
			`{"title":"nas (root): web rolled back","body":"web: rolled back (was ready), commit 01234567\n  web.service failed","type":"warning","tag":"ops"}`},
		"recovery is not left out": {[]state.Change{repaired}, true,
			`{"title":"nas (root): web ready","body":"web: ready (was rolled back)","type":"success","tag":"ops"}`},
		"a service that fails later": {[]state.Change{broken}, true,
			`{"title":"nas (root): db does not work","body":"db: does not work\n  db.service is unhealthy","type":"failure","tag":"ops"}`},
		"nothing left": {[]state.Change{updated}, true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			got := ""
			server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				var body json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
					t.Errorf("%s with %q: %v", r.Method, r.Header.Get("Content-Type"), err)
				}
				got = string(body)
			}))
			defer server.Close()
			a := Apprise{URL: server.URL, Tag: "ops", OnlyProblems: test.onlyProblems, Sender: "nas (root)"}
			if err := a.Send(t.Context(), test.changes); err != nil || got != test.want {
				t.Errorf("got %s, %v\nwant %s", got, err, test.want)
			}
		})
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
