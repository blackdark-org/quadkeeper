// Package notify tells people about changes through an Apprise API server.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/state"
)

// ErrPartly means that Apprise accepted the message, but at least one of the services behind it did not.
var ErrPartly = errors.New("Apprise could not reach every service")

type Apprise struct {
	// URL is the address to post to, for example http://apprise:8000/notify/home. URLFile names a file that holds it.
	URL     string
	URLFile string
	Tag     string
	// OnlyProblems leaves out changes that are neither a problem nor the end of one.
	OnlyProblems bool
	// Sender says which host and user the message is about.
	Sender string
	// Repository is the address of the Git repository. It is used to link commits.
	Repository string
}

type message struct {
	Title  string `json:"title"`
	Body   string `json:"body"`
	Type   string `json:"type"`
	Format string `json:"format"`
	Tag    string `json:"tag,omitempty"`
}

var client = http.Client{Timeout: 15 * time.Second}

// Send puts all changes into one message.
func (a Apprise) Send(ctx context.Context, changes []state.Change) error {
	if a.OnlyProblems {
		changes = slices.DeleteFunc(slices.Clone(changes), func(c state.Change) bool {
			return !c.Now.NeedsAttention() && !c.IsRecovery()
		})
	}
	if len(changes) == 0 {
		return nil
	}
	address := a.URL
	if a.URLFile != "" {
		data, err := os.ReadFile(a.URLFile)
		if err != nil {
			return err
		}
		address = strings.TrimSpace(string(data))
	}
	body, err := json.Marshal(a.compose(changes))
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, address, bytes.NewReader(body))
	if err != nil {
		return errors.New("the address of the Apprise server is not valid")
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return withoutAddress(err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
	switch response.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusNoContent:
		return errors.New("Apprise has no services configured under this address")
	case http.StatusFailedDependency:
		return ErrPartly
	default:
		return fmt.Errorf("Apprise answered %s", response.Status)
	}
}

// withoutAddress removes the address from an error, because it can contain a password or a token.
func withoutAddress(err error) error {
	var wrapped *url.Error
	if errors.As(err, &wrapped) {
		return wrapped.Err
	}
	return err
}
