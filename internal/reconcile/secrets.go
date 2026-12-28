package reconcile

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"path"

	"github.com/blackdark-org/quadkeeper/internal/component"
	"github.com/blackdark-org/quadkeeper/internal/host"
)

// podmanSecrets returns the Podman secrets on the host. They are read once per run and kept up to date after that.
func (p *run) podmanSecrets(ctx context.Context) (map[string]host.Secret, error) {
	if p.secrets == nil {
		secrets, err := p.Podman.Secrets(ctx)
		if err != nil {
			return nil, err
		}
		p.secrets = secrets
	}
	return p.secrets, nil
}

// describeSecret returns what Podman should store next to the value. The hash is keyed for the reason in component.Version.
func (p *run) describeSecret(name string, f component.File) host.Secret {
	mac := hmac.New(sha256.New, p.state.VersionKey)
	mac.Write([]byte(f.Path + "\x00"))
	mac.Write(f.Data)
	return host.Secret{Component: name, Hash: hex.EncodeToString(mac.Sum(nil))}
}

func (p *run) secretIsCurrent(ctx context.Context, name string, f component.File) (bool, error) {
	onHost, err := p.podmanSecrets(ctx)
	return onHost[path.Base(f.Path)] == p.describeSecret(name, f), err
}

func (p *run) writeSecret(ctx context.Context, name string, f component.File) error {
	isCurrent, err := p.secretIsCurrent(ctx, name, f)
	if err != nil || isCurrent {
		return err
	}
	secret := p.describeSecret(name, f)
	if err := p.Podman.SaveSecret(ctx, path.Base(f.Path), secret, f.Data); err != nil {
		return err
	}
	p.secrets[path.Base(f.Path)] = secret
	return nil
}

func (p *run) deleteSecret(ctx context.Context, name, file string) error {
	onHost, err := p.podmanSecrets(ctx)
	if err != nil || onHost[path.Base(file)].Component != name {
		return err
	}
	delete(p.secrets, path.Base(file))
	return p.Podman.DeleteSecret(ctx, path.Base(file))
}

func (p *run) isForeignSecret(ctx context.Context, name, file string) (bool, error) {
	onHost, err := p.podmanSecrets(ctx)
	secret, exists := onHost[path.Base(file)]
	return exists && secret.Component != name, err
}
