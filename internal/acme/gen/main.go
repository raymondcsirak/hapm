// Command gen writes providers.json: the DNS providers that lego supports and
// the settings each one takes. Run it after updating lego.
package main

import (
	"encoding/json"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

type field struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Optional    bool   `json:"optional"`
}

type provider struct {
	Code   string  `json:"code"`
	Name   string  `json:"name"`
	URL    string  `json:"url"`
	Fields []field `json:"fields"`
}

func main() {
	out, err := exec.Command("go", "list", "-m", "-f", "{{.Dir}}", "github.com/go-acme/lego/v5").Output()
	if err != nil {
		log.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(strings.TrimSpace(string(out)), "providers/dns/*/*.toml"))
	if err != nil {
		log.Fatal(err)
	}
	var list []provider
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			log.Fatal(err)
		}
		var t struct {
			Name, Code, URL string
			Configuration   struct{ Credentials, Additional map[string]string }
		}
		if err := toml.Unmarshal(data, &t); err != nil {
			log.Fatalf("%s: %v", file, err)
		}
		// These run a program and ask on a terminal.
		if t.Code == "exec" || t.Code == "manual" {
			continue
		}
		p := provider{Code: t.Code, Name: t.Name, URL: "https://go-acme.github.io/lego/dns/" + t.Code + "/", Fields: []field{}}
		add := func(values map[string]string, optional bool) {
			for name, description := range values {
				if strings.HasPrefix(description, "Alias") || optional && isTuning(name) {
					continue
				}
				p.Fields = append(p.Fields, field{name, strings.ReplaceAll(description, "`", ""), optional})
			}
		}
		add(t.Configuration.Credentials, false)
		add(t.Configuration.Additional, true)
		slices.SortFunc(p.Fields, func(a, b field) int {
			if a.Optional != b.Optional {
				if b.Optional {
					return -1
				}
				return 1
			}
			return strings.Compare(a.Name, b.Name)
		})
		list = append(list, p)
	}
	slices.SortFunc(list, func(a, b provider) int { return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)) })
	data, err := json.MarshalIndent(list, "", " ")
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("providers.json", append(data, '\n'), 0o644); err != nil {
		log.Fatal(err)
	}
}

func isTuning(name string) bool {
	for _, suffix := range []string{"_POLLING_INTERVAL", "_HTTP_TIMEOUT", "_TTL", "_SEQUENCE_INTERVAL"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}
