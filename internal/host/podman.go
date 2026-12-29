package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/blackdark-org/quadkeeper/internal/component"
)

type Podman struct {
	// Home is what systemd puts in place of %h.
	Home string
}

// Entries of an .image file that matter for the download, and the matching option of podman pull.
var pullOptions = map[string]string{
	"AuthFile": "--authfile", "CertDir": "--cert-dir", "Creds": "--creds", "TLSVerify": "--tls-verify",
	"Arch": "--arch", "OS": "--os", "Variant": "--variant",
}

func (Podman) Exists(ctx context.Context, reference string) (bool, error) {
	_, err := run(ctx, nil, "podman", "image", "exists", "--", reference)
	if err != nil && failedWithStatus(err) {
		return false, nil
	}
	return err == nil, err
}

// pullTimeout is enough for a large image on a slow line.
const pullTimeout = time.Hour

func (p Podman) Pull(ctx context.Context, image component.Image, reference string) error {
	ctx, cancel := withTimeout(ctx, pullTimeout)
	defer cancel()
	_, err := run(ctx, nil, "podman", p.pullArguments(image, reference)...)
	return err
}

func (p Podman) pullArguments(image component.Image, reference string) []string {
	args := []string{"pull", "--quiet"}
	specifiers := strings.NewReplacer("%%", "%", "%h", p.Home)
	for _, e := range image.Options {
		if option, ok := pullOptions[e.Key]; ok && e.Section == "Image" && e.Value != "" {
			args = append(args, option+"="+specifiers.Replace(e.Value))
		}
	}
	return append(args, "--", reference)
}

type Image struct {
	// Digest is the name of the image with its digest in place of the tag.
	Digest      string
	Healthcheck bool
}

func (Podman) Inspect(ctx context.Context, reference string) (Image, error) {
	out, err := run(ctx, nil, "podman", "image", "inspect", "--", reference)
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

// Secrets describes all Podman secrets of the user by name. It asks for them by ID, because names can contain spaces.
func (Podman) Secrets(ctx context.Context) (map[string]Secret, error) {
	list, err := run(ctx, nil, "podman", "secret", "ls", "--format={{.ID}}")
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(list.stdout)
	if len(ids) == 0 {
		return map[string]Secret{}, nil
	}
	details, err := run(ctx, nil, "podman", append([]string{"secret", "inspect", "--"}, ids...)...)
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

func (Podman) ResourceExists(ctx context.Context, isNetwork bool, name string) (bool, error) {
	kind := "volume"
	if isNetwork {
		kind = "network"
	}
	_, err := run(ctx, nil, "podman", kind, "exists", "--", name)
	if err != nil && failedWithStatus(err) {
		return false, nil
	}
	return err == nil, err
}

// NetworkUsers returns the units of all containers on a network, and the names of containers without one.
func (Podman) NetworkUsers(ctx context.Context, name string) ([]string, error) {
	out, err := run(ctx, nil, "podman", "ps", "--all", "--filter=network="+name, "--format=json")
	if err != nil {
		return nil, err
	}
	var containers []struct {
		Names  []string
		Labels map[string]string
	}
	if err := json.Unmarshal([]byte(out.stdout), &containers); err != nil {
		return nil, fmt.Errorf("podman ps: %w", err)
	}
	var users []string
	for _, c := range containers {
		if unit := c.Labels[unitLabel]; unit != "" {
			users = append(users, unit)
		} else {
			users = append(users, "container "+strings.Join(c.Names, " "))
		}
	}
	return users, nil
}

func (p Podman) DeleteNetwork(ctx context.Context, name string) error {
	exists, err := p.ResourceExists(ctx, true, name)
	if err != nil || !exists {
		return err
	}
	_, err = run(ctx, nil, "podman", "network", "rm", "--", name)
	return err
}

const keepLabel = "quadkeeper.keep"

func keeperName(image string) string {
	sum := sha256.Sum256([]byte(image))
	return "quadkeeper-keep-" + hex.EncodeToString(sum[:8])
}

// KeepImage creates a container that is never started. Podman does not prune images that a container uses.
func (Podman) KeepImage(ctx context.Context, image string) error {
	_, err := run(ctx, nil, "podman", "create", "--name="+keeperName(image), "--label="+keepLabel+"="+image,
		"--network=none", "--pull=never", "--", image, "true")
	return err
}

func (Podman) ReleaseImage(ctx context.Context, image string) error {
	_, err := run(ctx, nil, "podman", "rm", "--ignore", "--force", "--", keeperName(image))
	return err
}

func (Podman) KeptImages(ctx context.Context) (map[string]bool, error) {
	out, err := run(ctx, nil, "podman", "ps", "--all", "--filter=label="+keepLabel, "--format=json")
	if err != nil {
		return nil, err
	}
	var containers []struct{ Labels map[string]string }
	if err := json.Unmarshal([]byte(out.stdout), &containers); err != nil {
		return nil, fmt.Errorf("podman ps: %w", err)
	}
	kept := map[string]bool{}
	for _, c := range containers {
		kept[c.Labels[keepLabel]] = true
	}
	return kept, nil
}

const unitLabel = "PODMAN_SYSTEMD_UNIT"

type Health string

const (
	Healthy   Health = "healthy"
	Unhealthy Health = "unhealthy"
	Starting  Health = "starting"
)

// Health returns the result of the healthchecks of running containers, by the unit that started them.
func (Podman) Health(ctx context.Context) (map[string]Health, error) {
	out, err := run(ctx, nil, "podman", "ps", "--filter=label="+unitLabel, "--format=json")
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
				health[c.Labels[unitLabel]] = h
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
