package mapping

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/api2mcp/gateway/internal/domain"
)

func requireOutputMappingFailure(t *testing.T, err error) *domain.GatewayError {
	t.Helper()
	if err == nil {
		t.Fatal("error = nil, want Internal/INTERNAL output mapping failure")
	}
	var gatewayErr *domain.GatewayError
	if !errors.As(err, &gatewayErr) {
		t.Fatalf("error type = %T, want *domain.GatewayError (%v)", err, err)
	}
	if gatewayErr.Category != domain.CategoryInternal || gatewayErr.Code != domain.CodeInternal {
		t.Fatalf("error = %s/%s, want Internal/INTERNAL", gatewayErr.Category, gatewayErr.Code)
	}
	if gatewayErr.Message != "output mapping failed" {
		t.Fatalf("error message = %q, want fixed output mapping failed", gatewayErr.Message)
	}
	return gatewayErr
}

func TestApplyOutputSelectionRenameHideAndDefaultNames(t *testing.T) {
	body := map[string]any{
		"id":         "42",
		"name":       "pet-42",
		"status":     "available",
		"internalId": "secret-internal",
		"data": map[string]any{
			"meta": map[string]any{
				"owner": "alice",
			},
		},
	}
	mappings := []domain.OutputMapping{
		{FieldPath: "id", NewName: "id"},
		{FieldPath: "name"},
		{FieldPath: "status", Hidden: true},
		{FieldPath: "internalId", Hidden: true},
		{FieldPath: "data.meta.owner", NewName: "owner"},
	}

	got, err := ApplyOutput(body, mappings)
	if err != nil {
		t.Fatalf("ApplyOutput: %v", err)
	}
	want := map[string]any{
		"id":    "42",
		"name":  "pet-42",
		"owner": "alice",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ApplyOutput = %#v, want %#v", got, want)
	}

	prefixOnly, err := ApplyOutput(body, []domain.OutputMapping{{FieldPath: "$.data.meta.owner", NewName: "owner"}})
	if err != nil {
		t.Fatalf("ApplyOutput($. prefix): %v", err)
	}
	if !reflect.DeepEqual(prefixOnly, map[string]any{"owner": "alice"}) {
		t.Fatalf("ApplyOutput($. prefix) = %#v", prefixOnly)
	}
}

func TestApplyOutputNestedArrayProjection(t *testing.T) {
	body := map[string]any{
		"data": map[string]any{
			"items": []any{
				map[string]any{"name": "alpha", "extra": "x"},
				map[string]any{"extra": "missing-name"},
				map[string]any{"name": "beta"},
			},
		},
	}
	got, err := ApplyOutput(body, []domain.OutputMapping{
		{FieldPath: "data.items[].name", NewName: "names"},
	})
	if err != nil {
		t.Fatalf("ApplyOutput: %v", err)
	}
	want := map[string]any{"names": []any{"alpha", "beta"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ApplyOutput = %#v, want %#v", got, want)
	}

	t.Run("empty array yields empty slice", func(t *testing.T) {
		emptyBody := map[string]any{"data": map[string]any{"items": []any{}}}
		got, err := ApplyOutput(emptyBody, []domain.OutputMapping{
			{FieldPath: "data.items[].name", NewName: "names"},
		})
		if err != nil {
			t.Fatalf("ApplyOutput: %v", err)
		}
		want := map[string]any{"names": []any{}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("ApplyOutput = %#v, want %#v", got, want)
		}
		encoded, err := json.Marshal(got)
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		if string(encoded) != `{"names":[]}` {
			t.Fatalf("encoded = %s, want empty JSON array", encoded)
		}
	})

	t.Run("array of scalars with trailing marker", func(t *testing.T) {
		scalarBody := map[string]any{"tags": []string{"a", "b"}}
		got, err := ApplyOutput(scalarBody, []domain.OutputMapping{{FieldPath: "tags[]"}})
		if err != nil {
			t.Fatalf("ApplyOutput: %v", err)
		}
		if !reflect.DeepEqual(got, map[string]any{"tags": []any{"a", "b"}}) {
			t.Fatalf("ApplyOutput = %#v", got)
		}
	})
}

func TestApplyOutputMissingAndTypeMismatchFieldsAreOmitted(t *testing.T) {
	cases := []struct {
		name     string
		body     any
		mappings []domain.OutputMapping
		want     any
	}{
		{
			name:     "missing top level path",
			body:     map[string]any{"id": "1"},
			mappings: []domain.OutputMapping{{FieldPath: "name"}},
			want:     map[string]any{},
		},
		{
			name:     "missing nested path",
			body:     map[string]any{"data": map[string]any{}},
			mappings: []domain.OutputMapping{{FieldPath: "data.meta.owner", NewName: "owner"}},
			want:     map[string]any{},
		},
		{
			name:     "object path type mismatch",
			body:     map[string]any{"data": "not-an-object"},
			mappings: []domain.OutputMapping{{FieldPath: "data.meta", NewName: "meta"}},
			want:     map[string]any{},
		},
		{
			name:     "array path type mismatch",
			body:     map[string]any{"items": map[string]any{"name": "x"}},
			mappings: []domain.OutputMapping{{FieldPath: "items[].name", NewName: "names"}},
			want:     map[string]any{},
		},
		{
			name:     "non-object root body",
			body:     "not-an-object",
			mappings: []domain.OutputMapping{{FieldPath: "id"}},
			want:     map[string]any{},
		},
		{
			name:     "present nil value is kept",
			body:     map[string]any{"id": nil},
			mappings: []domain.OutputMapping{{FieldPath: "id"}},
			want:     map[string]any{"id": nil},
		},
		{
			name:     "hidden mapping alone produces empty object",
			body:     map[string]any{"id": "1"},
			mappings: []domain.OutputMapping{{FieldPath: "id", Hidden: true}},
			want:     map[string]any{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ApplyOutput(tc.body, tc.mappings)
			if err != nil {
				t.Fatalf("ApplyOutput: %v", err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ApplyOutput = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestApplyOutputEmptyMappingsPassThrough(t *testing.T) {
	body := map[string]any{"id": "42", "status": "available"}
	for _, mappings := range [][]domain.OutputMapping{nil, {}} {
		got, err := ApplyOutput(body, mappings)
		if err != nil {
			t.Fatalf("ApplyOutput: %v", err)
		}
		if !reflect.DeepEqual(got, body) {
			t.Fatalf("ApplyOutput = %#v, want passthrough %#v", got, body)
		}
	}
	got, err := ApplyOutput(nil, nil)
	if err != nil || got != nil {
		t.Fatalf("ApplyOutput(nil, nil) = %#v/%v, want nil/nil", got, err)
	}
}

func TestApplyOutputDoesNotMutateInput(t *testing.T) {
	body := map[string]any{
		"id": "42",
		"data": map[string]any{
			"items": []any{map[string]any{"name": "alpha"}},
		},
	}
	before, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("json.Marshal before: %v", err)
	}
	if _, err := ApplyOutput(body, []domain.OutputMapping{
		{FieldPath: "data.items[].name", NewName: "names"},
		{FieldPath: "id", Hidden: true},
	}); err != nil {
		t.Fatalf("ApplyOutput: %v", err)
	}
	after, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("json.Marshal after: %v", err)
	}
	if string(before) != string(after) {
		t.Fatalf("ApplyOutput mutated input: before=%s after=%s", before, after)
	}
}

func TestApplyOutputInvalidPersistedMappingsReturnSanitizedInternal(t *testing.T) {
	const (
		secretValue = "SECRET_PAYLOAD_VALUE_SENTINEL"
		secretField = "SECRET_FIELD_NAME_SENTINEL"
	)
	body := map[string]any{
		"id":         secretValue,
		secretField:  secretValue,
		"data":       map[string]any{"name": secretValue},
		"items":      []any{map[string]any{"name": secretValue}},
		"otherField": secretValue,
	}
	cases := []struct {
		name     string
		mappings []domain.OutputMapping
	}{
		{
			name:     "empty field path",
			mappings: []domain.OutputMapping{{NewName: "id"}},
		},
		{
			name:     "unsupported expression",
			mappings: []domain.OutputMapping{{FieldPath: "data.items[?(@.id)].name"}},
		},
		{
			name:     "double array marker",
			mappings: []domain.OutputMapping{{FieldPath: "data.items[][]"}},
		},
		{
			name:     "blank new name",
			mappings: []domain.OutputMapping{{FieldPath: "id", NewName: "  "}},
		},
		{
			name:     "invalid new name",
			mappings: []domain.OutputMapping{{FieldPath: "id", NewName: "bad name"}},
		},
		{
			name: "duplicate output name",
			mappings: []domain.OutputMapping{
				{FieldPath: "id", NewName: "value"},
				{FieldPath: "data.name", NewName: "value"},
			},
		},
		{
			name: "duplicate effective name with default",
			mappings: []domain.OutputMapping{
				{FieldPath: "data.name"},
				{FieldPath: "otherField", NewName: "name"},
			},
		},
		{
			name:     "path exceeds depth limit",
			mappings: []domain.OutputMapping{{FieldPath: strings.Repeat("a.", maxOutputPathDepth) + "a"}},
		},
		{
			name:     "path exceeds length limit",
			mappings: []domain.OutputMapping{{FieldPath: strings.Repeat("a", maxOutputPathLength+1)}},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ApplyOutput(body, tc.mappings)
			if got != nil {
				t.Fatalf("ApplyOutput returned %#v on failure, want nil", got)
			}
			gatewayErr := requireOutputMappingFailure(t, err)
			for _, sentinel := range []string{secretValue, secretField} {
				if strings.Contains(gatewayErr.Message, sentinel) || strings.Contains(gatewayErr.Error(), sentinel) {
					t.Fatalf("mapping error leaked payload sentinel %q: %v", sentinel, gatewayErr)
				}
			}
		})
	}
}

func TestApplyOutputNodeLimitReturnsSanitizedInternal(t *testing.T) {
	elements := make([]any, maxOutputNodes+2)
	for i := range elements {
		elements[i] = "SECRET_ELEMENT_SENTINEL"
	}
	body := map[string]any{"items": elements}
	got, err := ApplyOutput(body, []domain.OutputMapping{{FieldPath: "items[]", NewName: "items"}})
	if got != nil {
		t.Fatalf("ApplyOutput returned %#v on node limit, want nil", got)
	}
	gatewayErr := requireOutputMappingFailure(t, err)
	if strings.Contains(gatewayErr.Error(), "SECRET_ELEMENT_SENTINEL") {
		t.Fatalf("node limit error leaked payload: %v", gatewayErr)
	}
}

func TestApplyOutputDepthLimitAndBoundary(t *testing.T) {
	// A path at the maximum supported depth (32 segments) still maps.
	maxDepthPath := strings.Repeat("a.", maxOutputPathDepth-1) + "a"
	depthBody := map[string]any{}
	current := depthBody
	for i := 0; i < maxOutputPathDepth-1; i++ {
		next := map[string]any{}
		current["a"] = next
		current = next
	}
	current["a"] = "deep-value"
	got, err := ApplyOutput(depthBody, []domain.OutputMapping{{FieldPath: maxDepthPath, NewName: "value"}})
	if err != nil {
		t.Fatalf("ApplyOutput(max depth): %v", err)
	}
	if !reflect.DeepEqual(got, map[string]any{"value": "deep-value"}) {
		t.Fatalf("ApplyOutput(max depth) = %#v", got)
	}

	// The traversal guard itself rejects depth beyond the bound.
	state := &outputApplyState{}
	if err := state.visit(maxOutputDepth + 1); err == nil {
		t.Fatal("visit(maxOutputDepth+1) = nil, want Internal failure")
	} else {
		requireOutputMappingFailure(t, err)
	}
}
