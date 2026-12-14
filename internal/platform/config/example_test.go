package config

import (
	"bufio"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func repoPath(parts ...string) string {
	all := append([]string{"..", "..", ".."}, parts...)
	return filepath.Join(all...)
}

func TestExampleConfigMatchesContract(t *testing.T) {
	clearConfigEnv(t)
	path := repoPath("config", "example.yaml")

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read example config: %v", err)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parse example config: %v", err)
	}
	root := &doc
	if root.Kind == yaml.DocumentNode {
		root = root.Content[0]
	}
	if root.Kind != yaml.MappingNode {
		t.Fatalf("example config root kind = %d", root.Kind)
	}
	keys := make([]string, 0, len(root.Content)/2)
	for i := 0; i+1 < len(root.Content); i += 2 {
		keys = append(keys, root.Content[i].Value)
	}
	sort.Strings(keys)
	wantKeys := make([]string, 0, len(baseConfigPairs))
	for _, pair := range baseConfigPairs {
		wantKeys = append(wantKeys, pair[0])
	}
	sort.Strings(wantKeys)
	if !reflect.DeepEqual(keys, wantKeys) {
		t.Fatalf("example config keys = %v, want %v", keys, wantKeys)
	}

	cfg, err := loadAndValidate(t, path)
	if err != nil {
		t.Fatalf("load and validate example: %v", err)
	}
	want := Default()
	want.UpstreamBaseURL = "http://127.0.0.1:9090"
	want.SpecFilePath = "testdata/openapi/petstore.json"
	if !reflect.DeepEqual(*cfg, want) {
		t.Fatalf("example config = %#v, want defaults %#v", *cfg, want)
	}
	if cfg.ListenAddress != "127.0.0.1:8080" {
		t.Fatalf("example listen_address = %q, want loopback", cfg.ListenAddress)
	}
	if warning := cfg.EffectiveLog()[len(expectedEffectiveFieldNames)-1].Value; warning != "" {
		t.Fatalf("example config must be loopback, warning = %q", warning)
	}
}

func TestEnvExampleListsAllKeys(t *testing.T) {
	path := repoPath(".env.example")
	file, err := os.Open(path)
	if err != nil {
		t.Fatalf("open .env.example: %v", err)
	}
	defer file.Close()

	values := make(map[string]string)
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		name, value, ok := strings.Cut(line, "=")
		if !ok || !strings.HasPrefix(name, EnvPrefix) {
			continue
		}
		values[name] = value
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan .env.example: %v", err)
	}

	want := make([]string, 0, len(envBindings()))
	for _, binding := range envBindings() {
		want = append(want, binding.name)
	}
	sort.Strings(want)
	got := make([]string, 0, len(values))
	for name := range values {
		got = append(got, name)
	}
	sort.Strings(got)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf(".env.example keys = %v, want %v", got, want)
	}
	if value, ok := values[EnvPrefix+"UPSTREAM_BASE_URL"]; !ok || value != "" {
		t.Fatalf("required API2MCP_UPSTREAM_BASE_URL must be present and empty, got %q (present=%v)", value, ok)
	}
	if value, ok := values[EnvPrefix+"SPEC_FILE_PATH"]; !ok || value != "" {
		t.Fatalf("required API2MCP_SPEC_FILE_PATH must be present and empty, got %q (present=%v)", value, ok)
	}
}
