package render

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"strings"
	"text/template"

	"github.com/BurntSushi/toml"
	"go.yaml.in/yaml/v3"

	"github.com/blackdark-org/quadkeeper/internal/component"
)

// data is what templates can use. An error belongs to the components that need the missing part.
type data struct {
	instance              Instance
	values, secrets       map[string]any
	valuesErr, secretsErr error
}

func (r Repository) data(instance Instance, read func([]byte) ([]byte, error)) data {
	d := data{instance: instance}
	d.values, d.valuesErr = r.merged(instance, valuesDir, ".toml", func(text []byte) (parsed map[string]any, err error) {
		return parsed, toml.Unmarshal(text, &parsed)
	})
	d.secrets, d.secretsErr = r.merged(instance, secretsDir, ".yaml", func(text []byte) (parsed map[string]any, err error) {
		plain, err := read(text)
		if err != nil {
			return nil, err
		}
		if yaml.Unmarshal(plain, &parsed) != nil {
			return nil, errors.New("not a YAML table with names as keys") // the original error can quote a secret
		}
		return parsed, nil
	})
	return d
}

// merged reads the files for everyone, for the host and for the user. Later ones override earlier ones.
func (r Repository) merged(instance Instance, dir, ext string, parse func([]byte) (map[string]any, error)) (map[string]any, error) {
	all := map[string]any{}
	for _, name := range []string{"shared", instance.Host, instance.Host + "." + instance.User} {
		p := dir + "/" + name + ext
		f, ok := r.files[p]
		if !ok {
			continue
		}
		if f.Irregular {
			return nil, fmt.Errorf("%s: %w", p, errIrregular)
		}
		parsed, err := parse(f.Data)
		if err != nil {
			return nil, fmt.Errorf("%s: %s", p, strings.Join(strings.Fields(err.Error()), " "))
		}
		all = merge(all, parsed)
	}
	return all, nil
}

func merge(base, over map[string]any) map[string]any {
	merged := maps.Clone(base)
	for key, value := range over {
		if a, ok := merged[key].(map[string]any); ok {
			if b, ok := value.(map[string]any); ok {
				value = merge(a, b)
			}
		}
		merged[key] = value
	}
	return merged
}

var functions = template.FuncMap{
	"join": func(separator string, items []any) string {
		texts := make([]string, len(items))
		for i, item := range items {
			texts[i] = fmt.Sprint(item)
		}
		return strings.Join(texts, separator)
	},
	"json": func(value any) (string, error) {
		text, err := json.Marshal(value)
		return string(text), err
	},
}

// render fills in a template for the file target.
func (d data) render(target, text string) ([]byte, error) {
	parsed, err := template.New(target).Option("missingkey=error").Funcs(functions).Parse(text)
	if err != nil {
		return nil, err
	}
	isUnit := component.Classify(target) != component.Config
	content := map[string]any{"host": d.instance.Host, "user": d.instance.User}
	if d.valuesErr == nil {
		content["values"] = d.values
	}
	if d.secretsErr == nil && !isUnit {
		content["secrets"] = d.secrets
	}
	var out bytes.Buffer
	err = parsed.Execute(&out, content)
	switch {
	case err == nil && strings.Contains(out.String(), "<no value>"):
		return nil, errors.New("a value is missing")
	case err == nil:
		return out.Bytes(), nil
	case isUnit && strings.Contains(err.Error(), `no entry for key "secrets"`):
		return nil, errors.New("unit files cannot use secrets, because systemd shows them to every user; use podman_secrets or an env file")
	case d.secretsErr != nil && strings.Contains(err.Error(), `no entry for key "secrets"`):
		return nil, d.secretsErr
	case d.valuesErr != nil && strings.Contains(err.Error(), `no entry for key "values"`):
		return nil, d.valuesErr
	case d.secretsErr == nil && !isUnit:
		return nil, withoutValues(err)
	default:
		return nil, err
	}
}

var (
	// Up to the first > there is only text of the template itself. A value could look like the rest of the message.
	missingKey   = regexp.MustCompile(`^[^<]*<[^<>]*>: map has no entry for key "\w+"$`)
	templateLine = regexp.MustCompile(`^template: .*?:(\d+):`)
)

// withoutValues keeps an error of a template that could use secrets only if it is known not to quote a value.
func withoutValues(err error) error {
	if missingKey.MatchString(err.Error()) {
		return err
	}
	line := "?"
	if match := templateLine.FindStringSubmatch(err.Error()); match != nil {
		line = match[1]
	}
	return fmt.Errorf("line %s of the template does not work with its values; the reason is not shown, because it can contain a secret", line)
}

// secret returns the value for a key such as "paperless.db_password".
func (d data) secret(key string) ([]byte, error) {
	if d.secretsErr != nil {
		return nil, d.secretsErr
	}
	var value any = d.secrets
	for _, part := range strings.Split(key, ".") {
		table, _ := value.(map[string]any)
		value = table[part]
	}
	switch value.(type) {
	case nil:
		return nil, fmt.Errorf("%s: %w", key, errNoSecret)
	case map[string]any, []any:
		return nil, fmt.Errorf("%s is not a single value", key)
	}
	return []byte(fmt.Sprint(value)), nil
}
