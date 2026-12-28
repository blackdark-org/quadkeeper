package render

import (
	"errors"

	"github.com/getsops/sops/v3/decrypt"
	"go.yaml.in/yaml/v3"
)

// Decrypt opens a SOPS file. SOPS finds the key through its usual environment variables.
func Decrypt(text []byte) ([]byte, error) { return decrypt.Data(text, "yaml") }

// Encrypted returns a SOPS file with its values still encrypted. That is enough to check which secrets exist.
func Encrypted(text []byte) ([]byte, error) {
	var content map[string]any
	if yaml.Unmarshal(text, &content) != nil {
		return nil, errors.New("not a YAML table with names as keys")
	}
	if _, ok := content["sops"]; !ok {
		return nil, errors.New("the file is not encrypted with SOPS")
	}
	delete(content, "sops")
	return yaml.Marshal(content)
}
