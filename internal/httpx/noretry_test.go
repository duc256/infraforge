package httpx

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
)

// flakyServer answers the first request on each connection and drops the
// connection on the second, which is when net/http would replay a GET.
func flakyServer(t *testing.T) (string, *atomic.Int64, *atomic.Value) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	var requests atomic.Int64
	var encoding atomic.Value
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				br := bufio.NewReader(c)
				for i := range 2 {
					r, err := http.ReadRequest(br)
					if err != nil {
						return
					}
					requests.Add(1)
					encoding.Store(len(r.TransferEncoding) > 0 || r.ContentLength > 0)
					if i == 0 {
						io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
					}
				}
			}()
		}
	}()
	return "http://" + l.Addr().String(), &requests, &encoding
}

func twoGets(t *testing.T, rt http.RoundTripper, url string) error {
	t.Helper()
	var last error
	for range 2 {
		req, _ := http.NewRequest(http.MethodGet, url, nil)
		resp, err := rt.RoundTrip(req)
		if last = err; err == nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}
	return last
}

func TestNoRetrySendsOnce(t *testing.T) {
	url, requests, hasBody := flakyServer(t)
	if err := twoGets(t, NoRetry{&http.Transport{}}, url); err == nil {
		t.Error("the dropped request must surface as a failure")
	}
	if n := requests.Load(); n != 2 {
		t.Errorf("server saw %d requests, want exactly 2", n)
	}
	if hasBody.Load() == true {
		t.Error("GET was sent with a body")
	}
}

// Documents why NoRetry exists; if this fails, net/http changed its behavior.
func TestPlainTransportReplays(t *testing.T) {
	url, requests, _ := flakyServer(t)
	if err := twoGets(t, &http.Transport{}, url); err != nil || requests.Load() != 3 {
		t.Errorf("err %v, requests %d; expected a silent replay", err, requests.Load())
	}
}
