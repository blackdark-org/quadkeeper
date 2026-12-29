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
		"repository = \"https://me:hunter2@example.org/x\"":                                                 "contains a password",
		"repository = \"https://hunter2@example.org/x\"":                                                    "contains a password or user name",
		"repository = \"https://example.org/x?token=hunter2\"":                                              "contains a query",
		"repository = \"HTTPS://me:12/hunter2@example.org/x\"":                                              "contains an @",
		"repository = \"https://me:hunter2#1@example.org/x\"":                                               "not a valid address",
		"repository = \"https://me:hunter2%zz@example.org/x\"":                                              "not a valid address",
		"repository = \"https:/me:hunter2@example.org/x\"":                                                  "contains an @",
		"repository = \"ssh://git:hunter2@example.org/x\"":                                                  "contains a password",
		"[sops]\nage_key_file = \"key\"":                                                                    "absolute path",
		"[notifications]\nurl = \"http://a\"\nurl_file = \"/a\"":                                            "both url and url_file",
		"[serve]\ninterval = \"0s\"":                                                                        "at least one second",
		"branch = 1":                                                                                        "config.toml",
		"repository = \"git@example.org:x\"\nbranch = \"live\"\nhost = \"a\"\n[git]\nssh_key_file = \"/k\"": "",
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

func TestWebhookSecret(t *testing.T) {
	path := filepath.Join(t.TempDir(), "secret")
	if secret, err := (Serve{}).WebhookSecret(); secret != nil || err != nil {
		t.Errorf("without a file: %q, %v", secret, err)
	}
	for content, want := range map[string]string{"s3cret\n": "s3cret", " \n": ""} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if secret, err := (Serve{WebhookSecretFile: path}).WebhookSecret(); string(secret) != want || (err != nil) != (want == "") {
			t.Errorf("%q: %q, %v", content, secret, err)
		}
	}
}
