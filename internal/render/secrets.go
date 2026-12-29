package render

import (
	"errors"

	"github.com/getsops/sops/v3"
	"github.com/getsops/sops/v3/decrypt"
	"go.yaml.in/yaml/v3"
)

var errNotEncrypted = errors.New("the file is not encrypted with SOPS")

// Decrypt opens a SOPS file. SOPS finds the key through its usual environment variables.
func Decrypt(text []byte) ([]byte, error) {
	plain, err := decrypt.Data(text, "yaml")
	var aboutKeys sops.UserError
	switch {
	case err == nil:
		return plain, nil
	case errors.Is(err, sops.MetadataNotFound):
		return nil, errNotEncrypted
	case errors.As(err, &aboutKeys):
		return nil, err
	default: // the original error can quote a secret, or a hash that allows to test guesses for it
		return nil, errors.New("the file is damaged or was changed without SOPS")
	}
}

// Encrypted returns a SOPS file with its values still encrypted. That is enough to check which secrets exist.
func Encrypted(text []byte) ([]byte, error) {
	var content map[string]any
	if yaml.Unmarshal(text, &content) != nil {
		return nil, errors.New("not a YAML table with names as keys")
	}
	if _, ok := content["sops"]; !ok {
		return nil, errNotEncrypted
	}
	delete(content, "sops")
	return yaml.Marshal(content)
}
