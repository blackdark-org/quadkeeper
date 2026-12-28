package component

import (
	"fmt"
	"time"

	"github.com/BurntSushi/toml"
)

// Settings steer how quadkeeper treats a component. They are not part of its version.
type Settings struct {
	// Hold keeps a failed version in place instead of rolling back.
	Hold bool `json:"hold,omitempty"`
	// Settle is how long a service without a healthcheck has to stay up.
	Settle time.Duration `json:"settle"`
	// Timeout is how long the first check may take.
	Timeout time.Duration `json:"timeout"`
	// ConfirmAfter is the least time between the first check and the confirmation.
	ConfirmAfter time.Duration `json:"confirm_after"`
	// RecreateNetworks lets an update replace a network, which stops everything on it for a moment.
	RecreateNetworks bool `json:"recreate_networks,omitempty"`
	// DependsOn names the components that have to run before this one is updated.
	DependsOn []string `json:"depends_on,omitempty"`
	// RestartOn lists, by the file of a unit, further files whose change restarts it.
	RestartOn map[string][]string `json:"restart_on,omitempty"`
	// PodmanSecrets maps the name of a Podman secret to the key of its value.
	PodmanSecrets map[string]string `json:"-"`
}

var DefaultSettings = Settings{Settle: 5 * time.Second, Timeout: 5 * time.Minute, ConfirmAfter: 10 * time.Minute}

// Duration is written like "5m30s" in a file.
type Duration struct{ time.Duration }

func (d *Duration) UnmarshalText(text []byte) (err error) {
	d.Duration, err = time.ParseDuration(string(text))
	if err == nil && d.Duration < 0 {
		err = fmt.Errorf("%s is negative", text)
	}
	return err
}

func parseSettings(data []byte) (Settings, error) {
	file := struct {
		DependsOn []string `toml:"depends_on"`
		OnFailure string   `toml:"on_failure"`
		Recreate  bool     `toml:"recreate_networks"`
		Health    struct {
			Settle       Duration `toml:"settle"`
			Timeout      Duration `toml:"timeout"`
			ConfirmAfter Duration `toml:"confirm_after"`
		} `toml:"health"`
		RestartOn     map[string][]string `toml:"restart_on"`
		PodmanSecrets map[string]string   `toml:"podman_secrets"`
	}{OnFailure: "rollback"}
	file.Health.Settle.Duration = DefaultSettings.Settle
	file.Health.Timeout.Duration = DefaultSettings.Timeout
	file.Health.ConfirmAfter.Duration = DefaultSettings.ConfirmAfter

	meta, err := toml.Decode(string(data), &file)
	if err != nil {
		return Settings{}, err
	}
	if unknown := meta.Undecoded(); len(unknown) > 0 {
		return Settings{}, fmt.Errorf("unknown key %s", unknown[0])
	}
	if file.OnFailure != "rollback" && file.OnFailure != "hold" {
		return Settings{}, fmt.Errorf("on_failure is %q, expected rollback or hold", file.OnFailure)
	}
	if file.Health.Timeout.Duration <= file.Health.Settle.Duration {
		return Settings{}, fmt.Errorf("timeout has to be longer than settle")
	}
	return Settings{
		Hold:             file.OnFailure == "hold",
		Settle:           file.Health.Settle.Duration,
		Timeout:          file.Health.Timeout.Duration,
		ConfirmAfter:     file.Health.ConfirmAfter.Duration,
		DependsOn:        file.DependsOn,
		RecreateNetworks: file.Recreate,
		RestartOn:        file.RestartOn,
		PodmanSecrets:    file.PodmanSecrets,
	}, nil
}
