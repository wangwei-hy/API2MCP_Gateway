package httpapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/api2mcp/gateway/internal/domain"
)

func TestMapErrorStatusCodes(t *testing.T) {
	cases := []struct {
		code string
		cat  domain.ErrorCategory
		want int
	}{
		{domain.CodeNotFound, domain.CategoryValidation, http.StatusNotFound},
		{domain.CodeNameConflict, domain.CategoryValidation, http.StatusConflict},
		{domain.CodeEndpointConflict, domain.CategoryValidation, http.StatusConflict},
		{domain.CodeReferenceInUse, domain.CategoryValidation, http.StatusConflict},
		{domain.CodeInvalidArguments, domain.CategoryValidation, http.StatusUnprocessableEntity},
		{domain.CodeDatabaseUnavailable, domain.CategoryInternal, http.StatusServiceUnavailable},
		{domain.CodeInternal, domain.CategoryInternal, http.StatusInternalServerError},
	}
	for _, tc := range cases {
		status, body := MapError(domain.NewError(tc.cat, tc.code, "msg"))
		if status != tc.want {
			t.Fatalf("code %s status=%d want %d", tc.code, status, tc.want)
		}
		if body.Error.Code != tc.code || body.Error.Category != string(tc.cat) {
			t.Fatalf("code %s body=%+v", tc.code, body)
		}
	}
	status, body := MapError(errors.New("raw SECRET_STACK"))
	if status != http.StatusInternalServerError || body.Error.Code != domain.CodeInternal || strings.Contains(body.Error.Message, "SECRET") {
		t.Fatalf("unknown error leaked: status=%d body=%+v", status, body)
	}
}

func TestNewAPIUnknownDependencyReturns503(t *testing.T) {
	api := NewAPI(Dependencies{})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/services", strings.NewReader(`{"name":"x","base_url":"http://127.0.0.1:9090"}`))
	req.Header.Set("Content-Type", "application/json")
	api.Routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body ErrBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Error.Code != domain.CodeDatabaseUnavailable {
		t.Fatalf("error body=%s", rec.Body.String())
	}
}

func TestDecodeJSONRejectsUnknownFieldsAndOversize(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/services", strings.NewReader(`{"name":"x","unknown":1}`))
	var dst struct {
		Name string `json:"name"`
	}
	err := DecodeJSON(req, 1024, &dst)
	if err == nil || !domain.HasCode(err, domain.CodeInvalidArguments) {
		t.Fatalf("unknown field error = %v", err)
	}
	big := `{"name":"` + strings.Repeat("x", 2048) + `"}`
	req = httptest.NewRequest(http.MethodPost, "/api/v1/services", strings.NewReader(big))
	err = DecodeJSON(req, 1024, &dst)
	if err == nil || !domain.HasCode(err, domain.CodeRequestTooLarge) {
		t.Fatalf("oversize error = %v", err)
	}
}

func TestParsePageBounds(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/services?page=3&size=500", nil)
	page, size, offset := ParsePage(req)
	if page != 3 || size != 20 || offset != 40 {
		t.Fatalf("page=%d size=%d offset=%d", page, size, offset)
	}
}
