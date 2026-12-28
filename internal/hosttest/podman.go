package hosttest

import (
	"context"
	"errors"
	"maps"
	"path"
	"strings"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/host"
	"github.com/blackdark-org/quadkeeper/internal/unitfile"
)

// createResource does what a network or volume unit does: it leaves one that already exists as it is.
func (h *Host) createResource(text string) {
	unit, _ := unitfile.Parse([]byte(text))
	file := path.Base(unit.Last("Unit", "SourcePath"))
	resources := map[string]map[string]string{".network": h.Networks, ".volume": h.Volumes}[path.Ext(file)]
	name := "systemd-" + strings.TrimSuffix(file, path.Ext(file))
	if _, exists := resources[name]; resources != nil && !exists {
		resources[name] = text
	}
}

func (h *Host) ResourceExists(_ context.Context, isNetwork bool, name string) (bool, error) {
	resources := h.Volumes
	if isNetwork {
		resources = h.Networks
	}
	_, exists := resources[name]
	return exists, nil
}

func (h *Host) NetworkUsers(_ context.Context, name string) ([]string, error) {
	users := h.requiredBy(strings.TrimPrefix(name, "systemd-") + "-network.service")
	if guest := h.NetworkGuests[name]; guest != "" {
		users = append(users, guest)
	}
	return users, nil
}

func (h *Host) DeleteNetwork(ctx context.Context, name string) error {
	h.change("delete network " + name)
	if users, _ := h.NetworkUsers(ctx, name); len(users) > 0 {
		return errors.New("network is being used")
	}
	delete(h.Networks, name)
	return nil
}

func (h *Host) KeepImage(_ context.Context, image string) error {
	h.change("keep image " + image)
	h.Kept[image] = true
	return nil
}

func (h *Host) ReleaseImage(_ context.Context, image string) error {
	h.change("release image " + image)
	delete(h.Kept, image)
	return nil
}

func (h *Host) KeptImages(context.Context) (map[string]bool, error) { return maps.Clone(h.Kept), nil }

// Prune deletes all images that no container uses and makes the registry unreachable.
func (h *Host) Prune() {
	maps.DeleteFunc(h.Local, func(name, digest string) bool {
		for _, u := range h.units {
			if u.Active == "active" && strings.Contains(u.running, digest) {
				return false
			}
		}
		return !h.Kept[pin(name, digest)]
	})
	clear(h.Registry)
}

func (h *Host) health(u *unit) host.Health {
	b := h.behaviour(u)
	isRunning := u.Active == "active" || u.Sub == "start"
	switch {
	case !isRunning || b.Health == "":
		return ""
	case h.clock.Before(u.since.Add(b.HealthAfter)):
		return host.Starting
	default:
		return b.Health
	}
}

func (h *Host) Health(context.Context) (map[string]host.Health, error) {
	health := map[string]host.Health{}
	for name, u := range h.units {
		if result := h.health(u); result != "" {
			health[name] = result
		}
	}
	return health, nil
}

func (h *Host) Secrets(context.Context) (map[string]host.Secret, error) {
	return maps.Clone(h.PodmanSecrets), nil
}

func (h *Host) SaveSecret(_ context.Context, name string, secret host.Secret, value []byte) error {
	h.change("save secret " + name)
	h.PodmanSecrets[name], h.SecretValues[name] = secret, string(value)
	return nil
}

func (h *Host) DeleteSecret(_ context.Context, name string) error {
	h.change("delete secret " + name)
	delete(h.PodmanSecrets, name)
	delete(h.SecretValues, name)
	return nil
}

func (h *Host) Exists(_ context.Context, reference string) (bool, error) {
	if h.Local[reference] != "" {
		return true, nil
	}
	for name, digest := range h.Local {
		if pin(name, digest) == reference {
			return true, nil
		}
	}
	return false, nil
}

func (h *Host) Pull(_ context.Context, _ component.Image, reference string) error {
	h.change("pull " + reference)
	h.Pulls = append(h.Pulls, reference)
	for name, digest := range h.Registry {
		if name == reference || pin(name, digest) == reference {
			h.Local[name] = digest
			return nil
		}
	}
	return errors.New("manifest unknown")
}

func (h *Host) Inspect(_ context.Context, reference string) (host.Image, error) {
	for name, digest := range h.Local {
		if name == reference || pin(name, digest) == reference {
			return host.Image{Digest: pin(name, digest), Healthcheck: h.Healthchecks[digest]}, nil
		}
	}
	return host.Image{}, errors.New("no such image")
}

func pin(reference, digest string) string {
	return reference[:strings.LastIndexByte(reference, ':')] + "@" + digest
}
