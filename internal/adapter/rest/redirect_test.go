package rest

import (
	"errors"
	"net/http"
	"testing"
)

// TestCheckRedirectAlwaysUsesLastResponse is T-0106-6's unit-level redirect
// policy check: every 3xx is surfaced to the executor instead of followed.
func TestCheckRedirectAlwaysUsesLastResponse(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		req  *http.Request
		via  []*http.Request
	}{
		{name: "nil request", req: nil, via: nil},
		{name: "first redirect", req: &http.Request{URL: mustParseURL(t, "http://169.254.169.254/latest/meta-data/")}},
		{name: "loopback target", req: &http.Request{URL: mustParseURL(t, "http://127.0.0.1/")}},
		{name: "private target", req: &http.Request{URL: mustParseURL(t, "http://10.0.0.1/")}},
		{name: "after several hops", req: &http.Request{URL: mustParseURL(t, "http://example.test/x")}, via: []*http.Request{{}, {}, {}}},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := checkRedirect(tc.req, tc.via)
			if !errors.Is(err, http.ErrUseLastResponse) {
				t.Fatalf("checkRedirect() = %v, want http.ErrUseLastResponse", err)
			}
		})
	}
}
