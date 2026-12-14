package openapi

import (
	"context"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/api2mcp/gateway/internal/domain"
)

// countingGuard records dial and DNS calls. Import must never invoke either
// method; the counter proves the zero-network guarantee (AR-09, T-0102-2).
type countingGuard struct {
	mu           sync.Mutex
	dialCount    int
	resolveCount int
}

func (g *countingGuard) Dial(_ context.Context, _, _ string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.dialCount++
	return nil
}

func (g *countingGuard) Resolve(_ context.Context, _ string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.resolveCount++
	return nil
}

func (g *countingGuard) counts() (dial, resolve int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.dialCount, g.resolveCount
}

// TestRemoteRefImportPerformsNoNetworkAccess is T-0102-2. The fixture carries
// https://, file://, protocol-relative, and relative refs; importing it must
// succeed, record their $ref member pointers, ignore local "#" refs and invoke
// neither Dial nor Resolve.
func TestRemoteRefImportPerformsNoNetworkAccess(t *testing.T) {
	t.Parallel()

	guard := &countingGuard{}
	adapter := NewAdapter(defaultTestLimits(), guard)

	doc, err := importNoPanic(t, adapter, fixturePath("remote-ref.yaml"), defaultTestLimits())
	if err != nil {
		t.Fatalf("import remote-ref.yaml: %v", err)
	}

	want := []domain.JSONPointer{
		"/components/schemas/ExternalFile/$ref",
		"/components/schemas/ExternalHttp/$ref",
		"/components/schemas/ExternalHttps/$ref",
		"/components/schemas/ExternalProtocolRelative/$ref",
		"/components/schemas/ExternalRelative/$ref",
	}
	if !reflect.DeepEqual(doc.RemoteRefLocations, want) {
		t.Fatalf("RemoteRefLocations = %#v, want %#v", doc.RemoteRefLocations, want)
	}

	localPointers := []domain.JSONPointer{
		"/components/schemas/LocalAlias/$ref",
		"/components/schemas/Pet/allOf/0/$ref",
		"/paths/~1pets/get/responses/200/content/application~1json/schema/$ref",
	}
	for _, local := range localPointers {
		if containsPointer(doc.RemoteRefLocations, local) {
			t.Fatalf("local $ref %q must not be recorded as remote", local)
		}
	}
	for _, location := range doc.RemoteRefLocations {
		if !strings.HasSuffix(string(location), "/$ref") {
			t.Fatalf("recorded pointer %q does not identify the $ref member itself", location)
		}
	}

	dial, resolve := guard.counts()
	if dial != 0 || resolve != 0 {
		t.Fatalf("expected zero network activity, got dial=%d resolve=%d", dial, resolve)
	}
}

// TestLocalOnlyDocumentHasNoRemoteRefs guards against over-recording.
func TestLocalOnlyDocumentHasNoRemoteRefs(t *testing.T) {
	t.Parallel()

	adapter := NewAdapter(defaultTestLimits(), nil)
	doc, err := importNoPanic(t, adapter, fixturePath("petstore.json"), defaultTestLimits())
	if err != nil {
		t.Fatalf("import petstore.json: %v", err)
	}
	if len(doc.RemoteRefLocations) != 0 {
		t.Fatalf("local-only document recorded remote refs: %#v", doc.RemoteRefLocations)
	}
}

// TestCollectRemoteRefsStability checks deterministic ordering, the "$ref
// member itself" granularity, and that non-string $ref values are ignored.
func TestCollectRemoteRefsStability(t *testing.T) {
	t.Parallel()

	spec := map[string]any{
		"components": map[string]any{
			"schemas": map[string]any{
				"Zeta": map[string]any{"$ref": "https://example.com/z.yaml#/Z"},
				"Alpha": map[string]any{
					"$ref": "./alpha.yaml#/A",
					"items": []any{
						map[string]any{"$ref": "#/components/schemas/Local"},
						map[string]any{"$ref": 42},
					},
				},
			},
		},
	}

	want := []domain.JSONPointer{
		"/components/schemas/Alpha/$ref",
		"/components/schemas/Zeta/$ref",
	}
	first := collectRemoteRefs(spec)
	if !reflect.DeepEqual(first, want) {
		t.Fatalf("collectRemoteRefs = %#v, want %#v", first, want)
	}
	second := collectRemoteRefs(spec)
	if !reflect.DeepEqual(first, second) {
		t.Fatalf("collectRemoteRefs is not stable: %#v vs %#v", first, second)
	}
}

func TestEscapePointerToken(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"simple":     "simple",
		"a/b":        "a~1b",
		"a~b":        "a~0b",
		"a~/b":       "a~0~1b",
		"/pets/{id}": "~1pets~1{id}",
	}
	for input, want := range cases {
		if got := escapePointerToken(input); got != want {
			t.Errorf("escapePointerToken(%q) = %q, want %q", input, got, want)
		}
	}
}

func containsPointer(pointers []domain.JSONPointer, want domain.JSONPointer) bool {
	for _, pointer := range pointers {
		if pointer == want {
			return true
		}
	}
	return false
}
