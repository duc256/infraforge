// Package httpx holds HTTP helpers shared by the load generator and balancer.
package httpx

import (
	"io"
	"net/http"
)

// NoRetry wraps a transport so a request is sent at most once. net/http
// otherwise silently replays bodyless GETs when a reused connection fails,
// which would violate the contract's "no retries" rule and hide failures.
type NoRetry struct{ Base http.RoundTripper }

// RoundTrip implements http.RoundTripper. A non-nil body without GetBody makes
// net/http treat the request as non-replayable; the empty body is detected
// before sending, so the bytes on the wire are those of an ordinary GET.
func (t NoRetry) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body == nil || r.Body == http.NoBody {
		clone := *r
		clone.Body = io.NopCloser(eofReader{})
		clone.GetBody = nil
		r = &clone
	}
	return t.Base.RoundTrip(r)
}

type eofReader struct{}

func (eofReader) Read([]byte) (int, error) { return 0, io.EOF }
