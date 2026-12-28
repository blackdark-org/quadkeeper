// Package settings reads the settings file of an instance.
package settings

import (
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

type Settings struct {
	// Repository is an HTTPS or SSH address or a local path.
	Repository string `toml:"repository"`
	Branch     string `toml:"branch"`
	// Host is the name of this machine in hosts.toml.
	Host string `toml:"host"`
	Git  Git    `toml:"git"`
	SOPS SOPS   `toml:"sops"`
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
	s := Settings{Branch: "main"}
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
	if address, err := url.Parse(s.Repository); err == nil && address.User != nil {
		if _, hasPassword := address.User.Password(); hasPassword {
			return errors.New("repository contains a password; put it into the file that git.password_file names")
		}
	}
	for key, file := range map[string]string{
		"git.password_file": s.Git.PasswordFile, "git.ssh_key_file": s.Git.SSHKeyFile, "git.known_hosts_file": s.Git.KnownHostsFile,
		"sops.age_key_file": s.SOPS.AgeKeyFile,
	} {
		if file != "" && !filepath.IsAbs(file) {
			return fmt.Errorf("%s has to be an absolute path", key)
		}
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
