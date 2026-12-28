package serve

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

const payload = `{"ref":"refs/heads/main"}`

func sign(secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

type client struct {
	*testing.T
	address string
}

func start(t *testing.T, s Server) client {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s.Metrics = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("metrics")) }
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error)
	go func() { done <- s.Serve(ctx, listener) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("ended with %v", err)
		}
	})
	return client{t, "http://" + listener.Addr().String()}
}

func (c client) expect(want int, method, path, signature string) {
	c.Helper()
	request, err := http.NewRequest(method, c.address+path, strings.NewReader(payload))
	if err != nil {
		c.Fatal(err)
	}
	request.Header.Set("X-Hub-Signature-256", signature)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		c.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != want {
		c.Errorf("%s %s with %q: got %d, want %d", method, path, signature, response.StatusCode, want)
	}
}

func TestWebhooksDuringARunLeadToOneMore(t *testing.T) {
	begins, ends := make(chan bool), make(chan bool)
	c := start(t, Server{Interval: time.Hour, Secret: []byte("s3cret"), Run: func(context.Context) { begins <- true; <-ends }})
	<-begins
	for range 3 {
		c.expect(http.StatusAccepted, "POST", "/webhook", sign("s3cret"))
	}
	for _, signature := range []string{"", "sha256=", "sha256=zz", sign("other"), strings.TrimPrefix(sign("s3cret"), "sha256=")} {
		c.expect(http.StatusForbidden, "POST", "/webhook", signature)
	}
	ends <- true
	<-begins
	ends <- true
	select {
	case <-begins:
		t.Error("there was a third run")
		ends <- true
	case <-time.After(100 * time.Millisecond):
	}
}

func TestInterval(t *testing.T) {
	runs := make(chan bool)
	c := start(t, Server{Interval: time.Millisecond, Run: func(ctx context.Context) {
		select {
		case runs <- true:
		case <-ctx.Done():
		}
	}})
	for range 3 {
		<-runs
	}
	c.expect(http.StatusOK, "GET", "/healthz", "")
	c.expect(http.StatusOK, "GET", "/metrics", "")
	c.expect(http.StatusNotFound, "POST", "/webhook", sign(""))
}
