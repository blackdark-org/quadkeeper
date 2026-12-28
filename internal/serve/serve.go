// Package serve runs quadkeeper permanently instead of from a timer.
package serve

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

type Server struct {
	Interval time.Duration
	// Secret is what webhooks are signed with. Without one there are no webhooks.
	Secret []byte
	Run    func(ctx context.Context)
	// Metrics answers /metrics.
	Metrics http.HandlerFunc
}

// maxPayload is the size limit of GitHub for webhooks.
const maxPayload = 25 << 20

// Serve starts runs until ctx ends. A run that is active then is told to stop, and Serve waits for it.
func (s Server) Serve(ctx context.Context, listener net.Listener) error {
	// One place is enough: a run that has not started yet sees everything that was pushed before.
	wanted := make(chan struct{}, 1)
	server := &http.Server{
		Handler:           s.handler(wanted),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      time.Minute,
		IdleTimeout:       2 * time.Minute,
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	go func() { cancel(server.Serve(listener)) }()
	defer server.Close()

	for {
		s.Run(ctx)
		select {
		case <-ctx.Done():
			if cause := context.Cause(ctx); !errors.Is(cause, context.Canceled) {
				return cause
			}
			return nil
		case <-wanted:
		case <-time.After(s.Interval):
		}
	}
}

func (s Server) handler(wanted chan<- struct{}) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	mux.HandleFunc("GET /metrics", s.Metrics)
	if len(s.Secret) == 0 {
		return mux
	}
	mux.HandleFunc("POST /webhook", func(w http.ResponseWriter, r *http.Request) {
		if !s.isSigned(http.MaxBytesReader(w, r.Body, maxPayload), r.Header.Get("X-Hub-Signature-256")) {
			http.Error(w, "the signature is not valid", http.StatusForbidden)
			return
		}
		select {
		case wanted <- struct{}{}:
		default:
		}
		w.WriteHeader(http.StatusAccepted)
	})
	return mux
}

// isSigned hashes the payload while it arrives, so that a sender without the secret cannot fill the memory.
func (s Server) isSigned(payload io.Reader, header string) bool {
	signature, ok := strings.CutPrefix(header, "sha256=")
	want, err := hex.DecodeString(signature)
	if !ok || err != nil {
		return false
	}
	mac := hmac.New(sha256.New, s.Secret)
	if _, err := io.Copy(mac, payload); err != nil {
		return false
	}
	return hmac.Equal(mac.Sum(nil), want)
}
