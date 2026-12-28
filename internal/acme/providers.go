package acme

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
)

//go:generate go run ./gen

//go:embed providers.json
var providersJSON []byte

// Field is a setting of a DNS provider. Its name is lego's environment variable.
type Field struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Optional    bool   `json:"optional"`
}

// Provider is a DNS provider that lego supports.
type Provider struct {
	Code   string  `json:"code"`
	Name   string  `json:"name"`
	URL    string  `json:"url"`
	Fields []Field `json:"fields"`
}

// Providers lists all DNS providers by name.
var Providers = sync.OnceValue(func() []Provider {
	var list []Provider
	if err := json.Unmarshal(providersJSON, &list); err != nil {
		panic(err)
	}
	return list
})

// CheckConfig refuses settings that the provider does not have. They become
// environment variables, so an unknown one could change something else.
func CheckConfig(provider string, config map[string]string) error {
	i := slices.IndexFunc(Providers(), func(p Provider) bool { return p.Code == provider })
	if i < 0 {
		return fmt.Errorf("%q is not a known DNS provider", provider)
	}
	if len(config) == 0 {
		return fmt.Errorf("fill in at least one setting")
	}
	for name, value := range config {
		if !slices.ContainsFunc(Providers()[i].Fields, func(f Field) bool { return f.Name == name }) {
			return fmt.Errorf("%s has no setting %q", provider, name)
		}
		if value == "" || strings.ContainsRune(value, 0) {
			return fmt.Errorf("%s has no usable value", name)
		}
	}
	return nil
}
