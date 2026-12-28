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

// Digest returns the name of a local image with its digest in place of the tag.
func (Podman) Digest(ctx context.Context, reference string) (string, error) {
	out, err := run(ctx, nil, "podman", "image", "inspect", reference)
	if err != nil {
		return "", err
	}
	var images []struct {
		Digest      string
		RepoDigests []string
	}
	if err := json.Unmarshal([]byte(out.stdout), &images); err != nil || len(images) != 1 {
		return "", fmt.Errorf("podman image inspect %s: unexpected output", reference)
	}
	return matchDigest(reference, images[0].Digest, images[0].RepoDigests)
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
