package host

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/blackdark-org/quadkeeper/internal/component"
)

type Podman struct{}

// Entries of an .image file that matter for the download, and the matching option of podman pull.
var pullOptions = map[string]string{
	"AuthFile": "--authfile", "CertDir": "--cert-dir", "Creds": "--creds", "TLSVerify": "--tls-verify",
	"Arch": "--arch", "OS": "--os", "Variant": "--variant",
}

func (Podman) Exists(ctx context.Context, reference string) (bool, error) {
	_, err := run(ctx, nil, "podman", "image", "exists", reference)
	if err != nil && failedWithStatus(err) {
		return false, nil
	}
	return err == nil, err
}

func (Podman) Pull(ctx context.Context, image component.Image, reference string) error {
	args := []string{"pull", "--quiet"}
	for _, e := range image.Options {
		if option, ok := pullOptions[e.Key]; ok && e.Section == "Image" && e.Value != "" {
			args = append(args, option+"="+e.Value)
		}
	}
	_, err := run(ctx, nil, "podman", append(args, "--", reference)...)
	return err
}

// Image is a local image.
type Image struct {
	// Digest is the name of the image with its digest in place of the tag.
	Digest      string
	Healthcheck bool
}

func (Podman) Inspect(ctx context.Context, reference string) (Image, error) {
	out, err := run(ctx, nil, "podman", "image", "inspect", reference)
	if err != nil {
		return Image{}, err
	}
	return parseImage(out.stdout, reference)
}

func parseImage(text, reference string) (Image, error) {
	var images []struct {
		Digest      string
		RepoDigests []string
		Healthcheck *struct{ Test []string }
	}
	if err := json.Unmarshal([]byte(text), &images); err != nil || len(images) != 1 {
		return Image{}, fmt.Errorf("podman image inspect %s: unexpected output", reference)
	}
	image := Image{Digest: reference}
	if check := images[0].Healthcheck; check != nil {
		image.Healthcheck = len(check.Test) > 0 && check.Test[0] != "NONE"
	}
	if component.HasDigest(reference) {
		return image, nil
	}
	digest, err := matchDigest(reference, images[0].Digest, images[0].RepoDigests)
	image.Digest = digest
	return image, err
}

// Secret is what quadkeeper notes on a Podman secret. Both are empty for a secret that is not its own.
type Secret struct{ Component, Hash string }

const (
	componentLabel = "quadkeeper.component"
	hashLabel      = "quadkeeper.hash"
)

// Secrets describes all Podman secrets of the user by name.
func (Podman) Secrets(ctx context.Context) (map[string]Secret, error) {
	list, err := run(ctx, nil, "podman", "secret", "ls", "--format={{.Name}}")
	if err != nil {
		return nil, err
	}
	names := strings.Fields(list.stdout)
	if len(names) == 0 {
		return map[string]Secret{}, nil
	}
	details, err := run(ctx, nil, "podman", append([]string{"secret", "inspect", "--"}, names...)...)
	if err != nil {
		return nil, err
	}
	return parseSecrets(details.stdout)
}

func parseSecrets(text string) (map[string]Secret, error) {
	var found []struct {
		Spec struct {
			Name   string
			Labels map[string]string
		}
	}
	if err := json.Unmarshal([]byte(text), &found); err != nil {
		return nil, fmt.Errorf("podman secret inspect: %w", err)
	}
	secrets := map[string]Secret{}
	for _, s := range found {
		secrets[s.Spec.Name] = Secret{s.Spec.Labels[componentLabel], s.Spec.Labels[hashLabel]}
	}
	return secrets, nil
}

// SaveSecret creates or replaces a secret. The value goes through standard input, because other users can see arguments.
func (Podman) SaveSecret(ctx context.Context, name string, secret Secret, value []byte) error {
	_, err := runWithInput(ctx, value, "podman", "secret", "create", "--replace",
		"--label="+componentLabel+"="+secret.Component, "--label="+hashLabel+"="+secret.Hash, "--", name, "-")
	return err
}

func (Podman) DeleteSecret(ctx context.Context, name string) error {
	_, err := run(ctx, nil, "podman", "secret", "rm", "--ignore", "--", name)
	return err
}

type Health string

const (
	Healthy   Health = "healthy"
	Unhealthy Health = "unhealthy"
	Starting  Health = "starting"
)

// Health returns the result of the healthchecks of running containers, by the unit that started them.
func (Podman) Health(ctx context.Context) (map[string]Health, error) {
	out, err := run(ctx, nil, "podman", "ps", "--filter=label=PODMAN_SYSTEMD_UNIT", "--format=json")
	if err != nil {
		return nil, err
	}
	return parseHealth(out.stdout)
}

func parseHealth(text string) (map[string]Health, error) {
	var containers []struct {
		Labels map[string]string
		Status string
	}
	if err := json.Unmarshal([]byte(text), &containers); err != nil {
		return nil, fmt.Errorf("podman ps: %w", err)
	}
	health := map[string]Health{}
	for _, c := range containers {
		for _, h := range []Health{Healthy, Unhealthy, Starting} {
			if strings.HasSuffix(c.Status, "("+string(h)+")") {
				health[c.Labels["PODMAN_SYSTEMD_UNIT"]] = h
			}
		}
	}
	return health, nil
}

func matchDigest(reference, digest string, repoDigests []string) (string, error) {
	repository := reference
	if i := strings.LastIndexByte(repository, ':'); i > strings.LastIndexByte(repository, '/') {
		repository = repository[:i]
	}
	for _, candidate := range repoDigests {
		name, d, _ := strings.Cut(candidate, "@")
		// Podman completes short names such as "alpine" with a registry.
		if d == digest && (name == repository || strings.HasSuffix(name, "/"+repository)) {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("image %s has no digest", reference)
}
