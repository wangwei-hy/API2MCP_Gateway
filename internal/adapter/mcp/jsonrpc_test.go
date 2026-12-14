package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"

	"github.com/api2mcp/gateway/internal/domain"
)

func TestToJSONRPCErrorNil(t *testing.T) {
	if got := toJSONRPCError(nil); got != nil {
		t.Fatalf("toJSONRPCError(nil) = %#v, want nil", got)
	}
}

func TestToJSONRPCErrorGatewayValidation(t *testing.T) {
	cause := &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     domain.CodeInvalidArguments,
		Message:  `property "count" must be an integer`,
	}

	wire := toJSONRPCError(cause)
	if wire == nil {
		t.Fatal("toJSONRPCError returned nil")
	}
	if wire.Code != jsonrpc.CodeInvalidParams {
		t.Fatalf("code = %d, want %d", wire.Code, jsonrpc.CodeInvalidParams)
	}
	if wire.Message != cause.Message {
		t.Fatalf("message = %q, want %q", wire.Message, cause.Message)
	}
	data := decodeErrorData(t, wire.Data)
	if data.Category != string(domain.CategoryValidation) || data.Code != domain.CodeInvalidArguments {
		t.Fatalf("data category/code = %q/%q", data.Category, data.Code)
	}
	if data.Message != cause.Message {
		t.Fatalf("data message = %q, want %q", data.Message, cause.Message)
	}
	if data.UpstreamStatus != 0 {
		t.Fatalf("data upstream_status = %d, want 0 (omitted)", data.UpstreamStatus)
	}
}

func TestToJSONRPCErrorGatewayUpstream(t *testing.T) {
	cause := &domain.GatewayError{
		Category:       domain.CategoryUpstream,
		Code:           domain.CodeUpstreamHTTPStatus,
		Message:        "upstream returned a non-2xx status",
		UpstreamStatus: 503,
	}

	wire := toJSONRPCError(cause)
	if wire.Code != jsonrpc.CodeInternalError {
		t.Fatalf("code = %d, want %d", wire.Code, jsonrpc.CodeInternalError)
	}
	data := decodeErrorData(t, wire.Data)
	if data.Category != string(domain.CategoryUpstream) || data.Code != domain.CodeUpstreamHTTPStatus {
		t.Fatalf("data category/code = %q/%q", data.Category, data.Code)
	}
	if data.UpstreamStatus != 503 {
		t.Fatalf("data upstream_status = %d, want 503", data.UpstreamStatus)
	}
}

func TestToJSONRPCErrorContext(t *testing.T) {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(cause.Error(), func(t *testing.T) {
			wire := toJSONRPCError(cause)
			if wire.Code != jsonrpc.CodeInternalError {
				t.Fatalf("code = %d, want %d", wire.Code, jsonrpc.CodeInternalError)
			}
			data := decodeErrorData(t, wire.Data)
			if data.Category != string(domain.CategoryInternal) || data.Code != domain.CodeInternal {
				t.Fatalf("data category/code = %q/%q", data.Category, data.Code)
			}
			if strings.Contains(data.Message, cause.Error()) {
				t.Fatalf("data message leaked the context error: %q", data.Message)
			}
		})
	}
}

func TestToJSONRPCErrorDoesNotLeakInternalDetails(t *testing.T) {
	causes := []error{
		errors.New("BOOM_SECRET_STACK_TOKEN"),
		fmt.Errorf("wrapped: %w", errors.New("BOOM_SECRET_STACK_TOKEN")),
	}
	for index, cause := range causes {
		wire := toJSONRPCError(cause)
		if wire.Code != jsonrpc.CodeInternalError {
			t.Fatalf("case %d code = %d", index, wire.Code)
		}
		if strings.Contains(wire.Message, "BOOM_SECRET_STACK_TOKEN") {
			t.Fatalf("case %d message leaked the cause: %q", index, wire.Message)
		}
		data := decodeErrorData(t, wire.Data)
		if data.Category != string(domain.CategoryInternal) || data.Code != domain.CodeInternal {
			t.Fatalf("case %d data category/code = %q/%q", index, data.Category, data.Code)
		}
		if strings.Contains(data.Message, "BOOM_SECRET_STACK_TOKEN") {
			t.Fatalf("case %d data message leaked the cause: %q", index, data.Message)
		}
	}
}

func TestToJSONRPCErrorWrappedGatewayError(t *testing.T) {
	cause := &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     domain.CodeUnknownTool,
		Message:  "tool not found",
	}
	wire := toJSONRPCError(fmt.Errorf("handler: %w", cause))
	if wire.Code != jsonrpc.CodeInvalidParams {
		t.Fatalf("code = %d, want %d", wire.Code, jsonrpc.CodeInvalidParams)
	}
	data := decodeErrorData(t, wire.Data)
	if data.Code != domain.CodeUnknownTool {
		t.Fatalf("data code = %q, want %q", data.Code, domain.CodeUnknownTool)
	}
}

func TestWriteJSONRPCError(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		id         any
		code       int
		category   string
		codeString string
		message    string
		wantID     string
	}{
		{
			name:       "null id",
			status:     http.StatusOK,
			id:         nil,
			code:       jsonrpc.CodeParseError,
			category:   string(domain.CategoryValidation),
			codeString: domain.CodeMalformedRequest,
			message:    "malformed JSON-RPC request",
			wantID:     "null",
		},
		{
			name:       "string id preserved",
			status:     http.StatusRequestEntityTooLarge,
			id:         "req-1",
			code:       jsonrpc.CodeInvalidRequest,
			category:   string(domain.CategoryValidation),
			codeString: domain.CodeRequestTooLarge,
			message:    "request body too large",
			wantID:     `"req-1"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			writeJSONRPCError(recorder, tc.status, tc.id, tc.code, tc.category, tc.codeString, tc.message)

			if recorder.Code != tc.status {
				t.Fatalf("status = %d, want %d", recorder.Code, tc.status)
			}
			if got := recorder.Header().Get("Content-Type"); got != "application/json" {
				t.Fatalf("Content-Type = %q, want application/json", got)
			}

			payload := struct {
				JSONRPC string          `json:"jsonrpc"`
				ID      json.RawMessage `json:"id"`
				Error   struct {
					Code    int64           `json:"code"`
					Message string          `json:"message"`
					Data    json.RawMessage `json:"data"`
				} `json:"error"`
			}{}
			if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
				t.Fatalf("decode response: %v", err)
			}
			if payload.JSONRPC != "2.0" {
				t.Fatalf("jsonrpc = %q, want 2.0", payload.JSONRPC)
			}
			if got := string(payload.ID); got != tc.wantID {
				t.Fatalf("id = %s, want %s", got, tc.wantID)
			}
			if payload.Error.Code != int64(tc.code) {
				t.Fatalf("error.code = %d, want %d", payload.Error.Code, tc.code)
			}
			if payload.Error.Message != tc.message {
				t.Fatalf("error.message = %q, want %q", payload.Error.Message, tc.message)
			}
			data := decodeErrorData(t, payload.Error.Data)
			if data.Category != tc.category || data.Code != tc.codeString || data.Message != tc.message {
				t.Fatalf("data = %+v, want category=%q code=%q message=%q", data, tc.category, tc.codeString, tc.message)
			}
			if data.UpstreamStatus != 0 {
				t.Fatalf("upstream_status = %d, want omitted", data.UpstreamStatus)
			}
		})
	}
}

func TestMarshalErrorData(t *testing.T) {
	raw := marshalErrorData(string(domain.CategoryUpstream), domain.CodeUpstreamHTTPStatus, "hello", 418)
	data := decodeErrorData(t, raw)
	if data.Category != string(domain.CategoryUpstream) || data.Code != domain.CodeUpstreamHTTPStatus {
		t.Fatalf("data = %+v", data)
	}
	if data.Message != "hello" || data.UpstreamStatus != 418 {
		t.Fatalf("data = %+v", data)
	}

	withoutStatus, err := json.Marshal(errorData{Category: "Validation", Code: "X", Message: "m"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(withoutStatus), "upstream_status") {
		t.Fatalf("upstream_status must be omitted when zero: %s", withoutStatus)
	}
}

type decodedErrorData struct {
	Category       string `json:"category"`
	Code           string `json:"code"`
	Message        string `json:"message"`
	UpstreamStatus int    `json:"upstream_status"`
}

func decodeErrorData(t *testing.T, raw json.RawMessage) decodedErrorData {
	t.Helper()
	if len(raw) == 0 {
		t.Fatal("error data is empty")
	}
	var data decodedErrorData
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("decode error data %s: %v", raw, err)
	}
	return data
}
