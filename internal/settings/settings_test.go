package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	if s, err := LoadOptional(path); err != nil || s.Branch != "main" || s.Host == "" {
		t.Errorf("without a file: %+v, %v", s, err)
	}
	if _, err := Load(path); err == nil {
		t.Error("a missing file was accepted")
	}
	for text, problem := range map[string]string{
		"repository = \"ssh://git@example.org/x\"\nbranch = \"live\"\nhost = \"a\"\n[git]\nssh_key_file = \"/k\"": "",
		"repo = \"x\"": "unknown key repo",
		"repository = \"https://me:hunter2@example.org/x\"": "contains a password",
		"[sops]\nage_key_file = \"key\"":                    "absolute path",
		"branch = 1":                                        "config.toml",
	} {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		s, err := Load(path)
		switch {
		case problem == "" && (err != nil || s.Branch != "live" || s.Host != "a" || s.Git.SSHKeyFile != "/k"):
			t.Errorf("%q: %+v, %v", text, s, err)
		case problem != "" && (err == nil || !strings.Contains(err.Error(), problem) || strings.Contains(err.Error(), "hunter2")):
			t.Errorf("%q: %v", text, err)
		}
	}
}
