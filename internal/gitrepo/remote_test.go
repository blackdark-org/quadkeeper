package gitrepo

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

func gitCommand(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.org", "-c", "commit.gpgsign=false"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func origin(t *testing.T) (dir string, push func(content string) string) {
	dir = filepath.Join(t.TempDir(), "origin")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitCommand(t, dir, "init", "--quiet", "--initial-branch=main")
	return dir, func(content string) string {
		write(t, filepath.Join(dir, "file"), content, 0o644)
		gitCommand(t, dir, "add", ".")
		gitCommand(t, dir, "commit", "--quiet", "--message=x")
		return gitCommand(t, dir, "rev-parse", "HEAD")
	}
}

func serveHTTP(t *testing.T, dir string) *httptest.Server {
	backend := &cgi.Handler{
		Path: filepath.Join(gitCommand(t, dir, "--exec-path"), "git-http-backend"),
		Env:  []string{"GIT_PROJECT_ROOT=" + filepath.Dir(dir), "GIT_HTTP_EXPORT_ALL=1"},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user, password, _ := r.BasicAuth(); user != "me" || password != "secret" {
			w.Header().Set("WWW-Authenticate", "Basic")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		backend.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	return server
}

func expectRead(t *testing.T, r Remote, commit, content string) {
	t.Helper()
	tree, fetchError, err := r.Read(t.Context(), "file")
	if err != nil || fetchError != nil {
		t.Fatalf("got %v, %v", fetchError, err)
	}
	if tree.Commit != commit || len(tree.Files) != 1 || string(tree.Files[0].Data) != content {
		t.Errorf("got %+v, want %s at %s", tree, content, commit)
	}
}

func TestRemoteOverHTTP(t *testing.T) {
	dir, push := origin(t)
	first := push("one")
	server := serveHTTP(t, dir)
	password := filepath.Join(t.TempDir(), "password")
	write(t, password, "secret\n", 0o600)
	r := Remote{URL: server.URL + "/origin/.git", Branch: "main", Username: "me", PasswordFile: password, Dir: filepath.Join(t.TempDir(), "git")}

	expectRead(t, r, first, "one")
	expectRead(t, r, first, "one")
	expectRead(t, r, push("two"), "two")
	gitCommand(t, dir, "reset", "--quiet", "--hard", first)
	rewritten := push("rewritten")
	expectRead(t, r, rewritten, "rewritten")

	t.Run("damaged clone", func(t *testing.T) {
		damagePacks(t, r)
		expectRead(t, r, rewritten, "rewritten")
	})
	t.Run("wrong branch or password", func(t *testing.T) {
		other := r
		other.Branch = "nope"
		if _, fetchError, err := other.Read(t.Context(), "file"); fetchError == nil || err == nil || !strings.Contains(err.Error(), "no branch nope") {
			t.Errorf("got %v, %v", fetchError, err)
		}
		other = r
		other.PasswordFile, other.Dir = "", t.TempDir()
		if _, _, err := other.Read(t.Context(), "file"); err == nil {
			t.Error("no password was accepted")
		}
	})
	t.Run("many packs", func(t *testing.T) {
		for n := range maxPacks + 5 {
			content := fmt.Sprint("content ", n)
			expectRead(t, r, push(content), content)
		}
		if packs, _ := filepath.Glob(filepath.Join(r.Dir, "*/objects/pack/*.pack")); len(packs) >= maxPacks {
			t.Errorf("%d packs", len(packs))
		}
	})
	last := gitCommand(t, dir, "rev-parse", "HEAD")
	server.Close()
	tree, fetchError, err := r.Read(t.Context(), "file")
	if err != nil || fetchError == nil || tree.Commit != last {
		t.Errorf("unreachable: got %s, %v, %v", tree.Commit, fetchError, err)
	}
	r.URL += "x"
	if _, _, err := r.Read(t.Context(), "file"); err == nil {
		t.Error("the content of another repository was used")
	}
}

func TestDamagedCloneThatCannotBeReplaced(t *testing.T) {
	dir, push := origin(t)
	first := push("one")
	backend := serveHTTP(t, dir)
	var fetches atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/info/refs") {
			fetches.Add(1)
		}
		if fetches.Load() > 2 {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		backend.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	password := filepath.Join(t.TempDir(), "password")
	write(t, password, "secret\n", 0o600)
	r := Remote{URL: server.URL + "/origin/.git", Branch: "main", Username: "me", PasswordFile: password, Dir: filepath.Join(t.TempDir(), "git")}
	expectRead(t, r, first, "one")
	damagePacks(t, r)

	_, fetchError, err := r.Read(t.Context(), "file")
	if fetchError == nil || err == nil || !strings.Contains(err.Error(), "clone the repository again") || fetches.Load() != 3 {
		t.Errorf("got %v, %v after %d fetches", fetchError, err, fetches.Load())
	}
}

func damagePacks(t *testing.T, r Remote) {
	t.Helper()
	packs, _ := filepath.Glob(filepath.Join(r.Dir, "*/objects/pack/*.pack"))
	if len(packs) == 0 {
		t.Fatal("no packs")
	}
	for _, p := range packs {
		_ = os.Chmod(p, 0o600)
		write(t, p, "damaged", 0o600)
	}
}

func TestRemoteOverSSH(t *testing.T) {
	dir, push := origin(t)
	commit := push("one")
	keys := t.TempDir()
	newKey := func(name string) ssh.Signer {
		_, private, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		block, err := ssh.MarshalPrivateKey(private, "")
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(keys, name), string(pem.EncodeToMemory(block)), 0o600)
		signer, err := ssh.NewSignerFromKey(private)
		if err != nil {
			t.Fatal(err)
		}
		return signer
	}
	hostKey, clientKey := newKey("host"), newKey("client")
	address := serveSSH(t, dir, hostKey, clientKey.PublicKey())
	knownHosts := filepath.Join(keys, "known_hosts")
	t.Setenv("SSH_KNOWN_HOSTS", knownHosts)
	r := Remote{URL: "ssh://deploy@" + address + "/origin", Branch: "main", SSHKeyFile: filepath.Join(keys, "client"), Dir: t.TempDir()}

	write(t, knownHosts, knownhosts.Line([]string{address}, clientKey.PublicKey())+"\n", 0o600)
	if _, _, err := r.Read(t.Context(), "file"); err == nil {
		t.Error("a server with the wrong key was accepted")
	}
	write(t, knownHosts, knownhosts.Line([]string{address}, hostKey.PublicKey())+"\n", 0o600)
	expectRead(t, r, commit, "one")
}

func serveSSH(t *testing.T, dir string, hostKey ssh.Signer, client ssh.PublicKey) (address string) {
	config := &ssh.ServerConfig{PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
		if meta.User() != "deploy" || string(key.Marshal()) != string(client.Marshal()) {
			return nil, fmt.Errorf("denied")
		}
		return nil, nil
	}}
	config.AddHostKey(hostKey)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	serve := func(connection net.Conn) {
		defer connection.Close()
		_, channels, requests, err := ssh.NewServerConn(connection, config)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(requests)
		for c := range channels {
			channel, requests, err := c.Accept()
			if err != nil {
				return
			}
			for request := range requests {
				_ = request.Reply(request.Type == "exec", nil)
				if request.Type != "exec" {
					continue
				}
				cmd := exec.Command("git", "upload-pack", dir)
				cmd.Stdin, cmd.Stdout = channel, channel
				_ = cmd.Run()
				_, _ = channel.SendRequest("exit-status", false, []byte{0, 0, 0, 0})
				_ = channel.Close()
			}
		}
	}
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go serve(connection)
		}
	}()
	return listener.Addr().String()
}
