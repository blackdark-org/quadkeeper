// Package settings reads the settings file of an instance.
package settings

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/blackdark-org/quadkeeper/internal/component"
)

type Settings struct {
	// Repository is an HTTPS or SSH address or a local path.
	Repository string `toml:"repository"`
	Branch     string `toml:"branch"`
	// Host is the name of this machine in hosts.toml.
	Host string `toml:"host"`
	Git  Git    `toml:"git"`
	SOPS SOPS   `toml:"sops"`

	Notifications Notifications `toml:"notifications"`
	Metrics       Metrics       `toml:"metrics"`
	Serve         Serve         `toml:"serve"`
}

type Notifications struct {
	// URL is where an Apprise API server takes messages. URLFile is a file with it, if it contains something secret.
	URL     string `toml:"url"`
	URLFile string `toml:"url_file"`
	Tag     string `toml:"tag"`
	// OnlyProblems leaves out updates that work.
	OnlyProblems bool `toml:"only_problems"`
}

type Metrics struct {
	// File is written after every run, for the textfile collector of the Prometheus node exporter.
	File string `toml:"file"`
}

// Serve is only used by the permanent mode.
type Serve struct {
	Listen            string             `toml:"listen"`
	Interval          component.Duration `toml:"interval"`
	WebhookSecretFile string             `toml:"webhook_secret_file"`
}

// WebhookSecret returns nil if webhooks are not used.
func (s Serve) WebhookSecret() ([]byte, error) {
	if s.WebhookSecretFile == "" {
		return nil, nil
	}
	data, err := os.ReadFile(s.WebhookSecretFile)
	if err != nil {
		return nil, err
	}
	secret := bytes.TrimSpace(data)
	if len(secret) == 0 {
		return nil, fmt.Errorf("%s is empty", s.WebhookSecretFile)
	}
	return secret, nil
}

type Git struct {
	Username       string `toml:"username"`
	PasswordFile   string `toml:"password_file"`
	SSHKeyFile     string `toml:"ssh_key_file"`
	KnownHostsFile string `toml:"known_hosts_file"`
}

type SOPS struct {
	AgeKeyFile string `toml:"age_key_file"`
}

// Load reads a settings file. A file that does not exist gives the defaults and fs.ErrNotExist.
func Load(path string) (Settings, error) {
	s := Settings{Branch: "main", Serve: Serve{Listen: "127.0.0.1:9853", Interval: component.Duration{Duration: 5 * time.Minute}}}
	var err error
	if s.Host, err = os.Hostname(); err != nil {
		return s, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	meta, err := toml.Decode(string(data), &s)
	if err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	if unknown := meta.Undecoded(); len(unknown) > 0 {
		return s, fmt.Errorf("%s: unknown key %s", path, unknown[0])
	}
	if err := s.check(); err != nil {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// LoadOptional is Load for commands that also work without a settings file.
func LoadOptional(path string) (Settings, error) {
	s, err := Load(path)
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	return s, err
}

func (s Settings) check() error {
	if err := checkAddress(s.Repository); err != nil {
		return err
	}
	for key, file := range map[string]string{
		"git.password_file": s.Git.PasswordFile, "git.ssh_key_file": s.Git.SSHKeyFile, "git.known_hosts_file": s.Git.KnownHostsFile,
		"sops.age_key_file": s.SOPS.AgeKeyFile, "notifications.url_file": s.Notifications.URLFile, "metrics.file": s.Metrics.File,
		"serve.webhook_secret_file": s.Serve.WebhookSecretFile,
	} {
		if file != "" && !filepath.IsAbs(file) {
			return fmt.Errorf("%s has to be an absolute path", key)
		}
	}
	if s.Notifications.URL != "" && s.Notifications.URLFile != "" {
		return errors.New("notifications has both url and url_file")
	}
	if s.Serve.Interval.Duration < time.Second {
		return errors.New("serve.interval has to be at least one second")
	}
	return nil
}

// checkAddress refuses addresses that can contain a credential, because errors quote the address. For the same reason it
// does not quote it itself. Only a complete URL can contain one, not the short form git@host:path or a local path.
func checkAddress(repository string) error {
	scheme, _, _ := strings.Cut(strings.ToLower(repository), ":")
	isHTTP := scheme == "http" || scheme == "https"
	if !isHTTP && !strings.Contains(repository, "://") {
		return nil
	}
	address, err := url.Parse(repository)
	if err != nil {
		return errors.New("repository is not a valid address; if it contains a password, put that into the file that git.password_file names")
	}
	_, hasPassword := address.User.Password()
	switch {
	case hasPassword || isHTTP && address.User != nil:
		return errors.New("repository contains a password or user name; put them into git.username and the file that git.password_file names")
	case isHTTP && strings.Contains(repository, "@"): // a password with a slash or a hash sign ends the host too early
		return errors.New("repository contains an @; if it belongs to a password, put that into the file that git.password_file names, otherwise write %40")
	case isHTTP && address.RawQuery != "":
		return errors.New("repository contains a query, which can hold a token; put that into the file that git.password_file names")
	}
	return nil
}

// Export sets the environment variables through which SOPS and the SSH client find their files.
func (s Settings) Export() error {
	for name, file := range map[string]string{"SOPS_AGE_KEY_FILE": s.SOPS.AgeKeyFile, "SSH_KNOWN_HOSTS": s.Git.KnownHostsFile} {
		if file == "" {
			continue
		}
		if err := os.Setenv(name, file); err != nil {
			return err
		}
	}
	return nil
}
