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
	want.DatabaseURL = exampleDatabaseURL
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

	// .env.example is owned by T-V02-14. Every key it contains must be a known
	// binding, and every v0.1 binding must still be present, so the coverage
	// and typo detection stay intact. Since T-V02-14 the required keys carry
	// documented Compose defaults (config-v0.2.md: no value is generated; the
	// operator edits .env), so presence is asserted rather than emptiness.
	known := make(map[string]bool, len(envBindings()))
	for _, binding := range envBindings() {
		known[binding.name] = true
	}
	// v0.3 keys added by T-V03-07 (config-logging-v0.3.md §1.1). They are
	// documented in .env.example as placeholders and validated by
	// config.LoadV03 rather than the v0.2 envBindings table.
	for _, name := range []string{
		EnvCredentialMasterKey, EnvBootstrapAdminUsername, EnvBootstrapAdminPassword,
		EnvAdminJWTIssuer, EnvAdminJWTAudience, EnvAdminJWTAlgorithms,
		EnvAdminJWTSigningKID, EnvAdminJWTKeysJSON,
		EnvClientJWTIssuer, EnvClientJWTAudience, EnvClientJWTAlgorithms, EnvClientJWTKeysJSON,
		EnvJWTLeewaySeconds, EnvAdminJWTTTLSeconds, EnvSessionAbsoluteSeconds, EnvSessionIdleSeconds,
		EnvArgon2MemoryKiB, EnvArgon2Iterations, EnvArgon2Parallelism,
		EnvDefaultRateLimitPerMinute, EnvRateLimitWindowSeconds,
		EnvCSRFCookieName, EnvCSRFHeaderName, EnvSessionCookieName,
		EnvLoginAccountFailThreshold, EnvLoginAccountWindowSeconds, EnvLoginAccountLockSeconds,
		EnvLoginIPFailThreshold, EnvLoginIPWindowSeconds, EnvLoginIPBackoffSeconds,
		EnvAPIKeyFailThreshold, EnvAPIKeyFailWindowSeconds, EnvAPIKeyFailBackoffSeconds,
	} {
		known[name] = true
	}
	for name := range values {
		if !known[name] {
			t.Fatalf(".env.example contains unknown key %q", name)
		}
	}
	v01Fields := map[string]bool{
		fieldListenAddress: true, fieldLogLevel: true, fieldMCPEndpoint: true,
		fieldHealthEndpoint: true, fieldUpstreamBaseURL: true, fieldConnectTimeout: true,
		fieldRequestTimeout: true, fieldSpecFilePath: true, fieldSpecMaxBytes: true,
		fieldSchemaMaxDepth: true, fieldSchemaMaxNodes: true, fieldMCPMaxRequestBytes: true,
		fieldUpstreamMaxResponseBytes: true, fieldRedirectPolicy: true,
	}
	for _, binding := range envBindings() {
		if !v01Fields[binding.field] {
			continue
		}
		if _, ok := values[binding.name]; !ok {
			t.Fatalf(".env.example is missing v0.1 key %q", binding.name)
		}
	}
	if value, ok := values[EnvPrefix+"UPSTREAM_BASE_URL"]; !ok || strings.TrimSpace(value) == "" {
		t.Fatalf("required API2MCP_UPSTREAM_BASE_URL must be present and non-empty, got %q (present=%v)", value, ok)
	}
	if value, ok := values[EnvPrefix+"SPEC_FILE_PATH"]; !ok || strings.TrimSpace(value) == "" {
		t.Fatalf("required API2MCP_SPEC_FILE_PATH must be present and non-empty, got %q (present=%v)", value, ok)
	}
}
