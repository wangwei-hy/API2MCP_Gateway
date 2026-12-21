package ent

import (
	"reflect"
	"testing"
	"time"

	"github.com/api2mcp/gateway/internal/domain"
)

func mapperFixTime() time.Time {
	return time.Date(2026, 12, 17, 1, 2, 3, 0, time.UTC)
}

func TestMapperApiServiceRoundTrip(t *testing.T) {
	in := domain.ApiService{
		ID:          "svc-1",
		Name:        "petstore",
		Description: "sample",
		Tags:        []string{"pets", "v0.2"},
		BaseURL:     "http://127.0.0.1:9090",
		Status:      domain.ServiceStatusActive,
		CreatedAt:   mapperFixTime(),
		UpdatedAt:   mapperFixTime().Add(time.Minute),
	}
	out := apiServiceFromEnt(apiServiceToEnt(in))
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("api service round trip mismatch:\nin  =%+v\nout =%+v", in, out)
	}
}

func TestMapperSpecVersionRoundTrip(t *testing.T) {
	in := domain.SpecVersion{
		ID:             "spec-1",
		ServiceID:      "svc-1",
		Version:        "v1",
		RawSpec:        []byte(`{"openapi":"3.0.3"}`),
		SHA256:         "abc123",
		Title:          "Petstore",
		Format:         "json",
		OpenAPIVersion: "3.0.3",
		SizeBytes:      21,
		CreatedAt:      mapperFixTime(),
	}
	out := specVersionFromEnt(specVersionToEnt(in))
	if out.ID != in.ID || out.ServiceID != in.ServiceID || out.Version != in.Version ||
		out.SHA256 != in.SHA256 || out.Title != in.Title || out.Format != in.Format ||
		out.OpenAPIVersion != in.OpenAPIVersion || out.SizeBytes != in.SizeBytes ||
		!reflect.DeepEqual(out.RawSpec, in.RawSpec) {
		t.Fatalf("spec version round trip mismatch: in=%+v out=%+v", in, out)
	}
}

func TestMapperToolDraftRoundTrip(t *testing.T) {
	in := domain.ToolDraft{
		ID:                  "tool-1",
		TargetServerID:      "srv-1",
		Name:                "getPet",
		Description:         "Get a pet",
		SourceOperationID:   "op-1",
		SourceSpecVersionID: "spec-1",
		Status:              domain.ToolStatusPublished,
		InputSchema:         domain.JSONSchemaObject{"type": "object"},
		CreatedAt:           mapperFixTime(),
		UpdatedAt:           mapperFixTime(),
	}
	out := toolDraftFromEnt(toolDraftToEnt(in))
	if out.ID != in.ID || out.TargetServerID != in.TargetServerID || out.Name != in.Name ||
		out.Description != in.Description || out.SourceOperationID != in.SourceOperationID ||
		out.SourceSpecVersionID != in.SourceSpecVersionID || out.Status != in.Status ||
		!reflect.DeepEqual(out.InputSchema, in.InputSchema) {
		t.Fatalf("tool draft round trip mismatch: in=%+v out=%+v", in, out)
	}
}

func TestMapperParameterMappingRoundTrip(t *testing.T) {
	ref := "cred-ref-1"
	in := domain.ParameterMapping{
		Name:            "id",
		RenamedTo:       "petId",
		Type:            "string",
		Required:        true,
		DefaultValue:    "42",
		EnumValues:      []any{"a", "b"},
		Location:        domain.LocationPath,
		TargetField:     "id",
		Hidden:          false,
		CredentialRefID: &ref,
	}
	out := parameterMappingFromEnt(parameterMappingToEnt("draft-1", "map-1", in))
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("parameter mapping round trip mismatch:\nin  =%+v\nout =%+v", in, out)
	}
}

func TestMapperOutputMappingRoundTrip(t *testing.T) {
	in := domain.OutputMapping{FieldPath: "data.name", NewName: "name", Hidden: false, Sensitive: true}
	out := outputMappingFromEnt(outputMappingToEnt("draft-1", "out-1", in))
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("output mapping round trip mismatch: in=%+v out=%+v", in, out)
	}
}

func TestMapperToolSnapshotHasNoMutableStatus(t *testing.T) {
	in := domain.ToolSnapshot{
		Name:                "getPet",
		Description:         "Get a pet",
		InputSchema:         domain.JSONSchemaObject{"type": "object"},
		CredentialRefIDs:    []string{"cred-ref-1"},
		SourceOperationID:   "op-1",
		SourceSpecVersionID: "spec-1",
	}
	m, err := toolSnapshotToEnt(in)
	if err != nil {
		t.Fatalf("toolSnapshotToEnt: %v", err)
	}
	for _, forbidden := range []string{"status", "enabled"} {
		if _, found := m[forbidden]; found {
			t.Fatalf("published snapshot map must not contain %q: %v", forbidden, m)
		}
	}
	out, err := toolSnapshotFromEnt(m)
	if err != nil {
		t.Fatalf("toolSnapshotFromEnt: %v", err)
	}
	if out.Name != in.Name || out.Description != in.Description ||
		!reflect.DeepEqual(out.InputSchema, in.InputSchema) ||
		!reflect.DeepEqual(out.CredentialRefIDs, in.CredentialRefIDs) ||
		out.SourceOperationID != in.SourceOperationID || out.SourceSpecVersionID != in.SourceSpecVersionID {
		t.Fatalf("snapshot round trip mismatch: in=%+v out=%+v", in, out)
	}
}

func TestMapperPublishedToolVersionRoundTrip(t *testing.T) {
	in := domain.PublishedToolVersion{
		ID:        "pub-1",
		ToolID:    "tool-1",
		Version:   1,
		CreatedAt: mapperFixTime(),
		Snapshot: domain.ToolSnapshot{
			Name:        "getPet",
			InputSchema: domain.JSONSchemaObject{"type": "object"},
		},
	}
	e, err := publishedToolVersionToEnt(in)
	if err != nil {
		t.Fatalf("publishedToolVersionToEnt: %v", err)
	}
	out, err := publishedToolVersionFromEnt(e)
	if err != nil {
		t.Fatalf("publishedToolVersionFromEnt: %v", err)
	}
	if out.ID != in.ID || out.ToolID != in.ToolID || out.Version != in.Version ||
		out.Snapshot.Name != in.Snapshot.Name {
		t.Fatalf("published version round trip mismatch: in=%+v out=%+v", in, out)
	}
}

func TestMapperMcpServerRoundTrip(t *testing.T) {
	in := domain.McpServer{
		ID:        "srv-1",
		Name:      "sales-mcp",
		Endpoint:  "/mcp/sales",
		Transport: "streamable_http",
		Enabled:   true,
		CreatedAt: mapperFixTime(),
		UpdatedAt: mapperFixTime(),
	}
	out := mcpServerFromEnt(mcpServerToEnt(in))
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("mcp server round trip mismatch: in=%+v out=%+v", in, out)
	}
}

func TestMapperNilInputsAreSafe(t *testing.T) {
	if got := apiServiceFromEnt(nil); got.ID != "" {
		t.Fatalf("nil api service mapped to %+v", got)
	}
	if got := specVersionFromEnt(nil); got.ID != "" {
		t.Fatalf("nil spec version mapped to %+v", got)
	}
	if got := toolDraftFromEnt(nil); got.ID != "" {
		t.Fatalf("nil tool draft mapped to %+v", got)
	}
	if got := parameterMappingFromEnt(nil); got.Name != "" {
		t.Fatalf("nil parameter mapping mapped to %+v", got)
	}
	if got := outputMappingFromEnt(nil); got.FieldPath != "" {
		t.Fatalf("nil output mapping mapped to %+v", got)
	}
	if got := mcpServerFromEnt(nil); got.ID != "" {
		t.Fatalf("nil mcp server mapped to %+v", got)
	}
	if got := serverToolAssociationFromEnt(nil); got.ID != "" {
		t.Fatalf("nil association mapped to %+v", got)
	}
	if _, err := toolSnapshotFromEnt(nil); err == nil {
		t.Fatal("nil snapshot map must be rejected")
	}
	if _, err := publishedToolVersionFromEnt(nil); err != nil {
		t.Fatalf("nil published version should yield zero value without error: %v", err)
	}
}
