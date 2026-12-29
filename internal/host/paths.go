// Package host talks to systemd and Podman on the machine it runs on.
package host

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
)

type Paths struct {
	// Home is what systemd puts in place of %h.
	Home    string
	Quadlet string
	Units   string
	State   string
	Runtime string
	// Settings is the settings file.
	Settings string
}

type User struct {
	Name string
	Root bool
}

// Current returns the user the instance acts for and where its files go, see "Paths" in docs/design.md.
func Current() (User, Paths, error) {
	u, err := user.Current()
	if err != nil {
		return User{}, Paths{}, err
	}
	if u.Uid == "0" {
		return User{u.Username, true}, Paths{
			Home:    u.HomeDir,
			Quadlet: "/etc/containers/systemd/quadkeeper",
			Units:   "/etc/systemd/system",
			State:   "/var/lib/quadkeeper",
			Runtime: "/run/quadkeeper",

			Settings: "/etc/quadkeeper/config.toml",
		}, nil
	}
	runtime := os.Getenv("XDG_RUNTIME_DIR")
	if runtime == "" {
		runtime = "/run/user/" + u.Uid
		// systemctl and podman need it as well.
		if err := os.Setenv("XDG_RUNTIME_DIR", runtime); err != nil {
			return User{}, Paths{}, err
		}
	}
	if _, err := os.Stat(runtime); err != nil {
		return User{}, Paths{}, fmt.Errorf("user %s has no runtime directory; turn on lingering with: loginctl enable-linger %s", u.Username, u.Username)
	}
	return User{u.Username, false}, Paths{
		Home:    u.HomeDir,
		Quadlet: filepath.Join(u.HomeDir, ".config/containers/systemd/quadkeeper"),
		Units:   filepath.Join(u.HomeDir, ".config/systemd/user"),
		State:   filepath.Join(u.HomeDir, ".local/state/quadkeeper"),
		Runtime: filepath.Join(runtime, "quadkeeper"),

		Settings: filepath.Join(u.HomeDir, ".config/quadkeeper/config.toml"),
	}, nil
}
