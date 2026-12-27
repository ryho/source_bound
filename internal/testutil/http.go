package testutil

import (
	"io"
	"net/http"
	"strings"
)

// RoundTripper allows tests to intercept HTTP requests without opening a socket.
type RoundTripper func(*http.Request) (*http.Response, error)

func (f RoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// JSONResponse constructs a response for a stub HTTP client.
func JSONResponse(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}
