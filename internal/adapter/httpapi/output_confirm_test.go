package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"
)

type outputMappingsResponse struct {
	OutputMappings []struct {
		FieldPath string `json:"field_path"`
		NewName   string `json:"new_name"`
		Hidden    bool   `json:"hidden"`
		Sensitive bool   `json:"sensitive"`
	} `json:"output_mappings"`
}

func TestSaveOutputSensitiveExposureConfirmation(t *testing.T) {
	api := newTestAPI()

	rec := do(api, http.MethodPost, "/api/v1/tools", `{"name":"getPet","target_server_id":"srv-1","source_operation_id":"op-1","source_spec_version_id":"spec-1"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create draft: %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || created.ID == "" {
		t.Fatalf("decode created draft: %v %s", err, rec.Body.String())
	}
	path := "/api/v1/tools/" + created.ID + "/output"

	// Without confirmation the sensitive field stays hidden even if the client
	// sends hidden=false.
	rec = do(api, http.MethodPut, path, `{"output_mappings":[{"field_path":"id","new_name":"id","hidden":false},{"field_path":"password","new_name":"password","hidden":false}]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("save output default: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(api, http.MethodGet, "/api/v1/tools/"+created.ID+"/mappings", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get mappings: %d %s", rec.Code, rec.Body.String())
	}
	var got outputMappingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode mappings: %v", err)
	}
	if len(got.OutputMappings) != 2 || got.OutputMappings[1].FieldPath != "password" ||
		!got.OutputMappings[1].Hidden || !got.OutputMappings[1].Sensitive {
		t.Fatalf("sensitive field was not default-hidden: %s", rec.Body.String())
	}

	// With explicit confirmation the sensitive field is exposed.
	rec = do(api, http.MethodPut, path, `{"output_mappings":[{"field_path":"id","new_name":"id","hidden":false},{"field_path":"password","new_name":"password","hidden":false}],"confirm_sensitive_exposure":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("save output confirmed: %d %s", rec.Code, rec.Body.String())
	}
	rec = do(api, http.MethodGet, "/api/v1/tools/"+created.ID+"/mappings", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get mappings after confirm: %d %s", rec.Code, rec.Body.String())
	}
	got = outputMappingsResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode mappings after confirm: %v", err)
	}
	if len(got.OutputMappings) != 2 || got.OutputMappings[1].FieldPath != "password" ||
		got.OutputMappings[1].Hidden || !got.OutputMappings[1].Sensitive {
		t.Fatalf("confirmed sensitive field not exposed: %s", rec.Body.String())
	}
}
