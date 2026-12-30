// Command load-balancer is the trusted round-robin reference balancer.
package main

import (
	"context"
	"net/url"
	"os"
	"strings"

	"github.com/duc256/infraforge/internal/reference"
	"github.com/duc256/infraforge/internal/reference/balancer"
)

func main() { reference.Main(serve) }

func serve(ctx context.Context) error {
	var upstreams []*url.URL
	for name := range strings.SplitSeq(os.Getenv("UPSTREAMS"), ",") {
		if name != "" {
			upstreams = append(upstreams, &url.URL{Scheme: "http", Host: name + ":8080"})
		}
	}
	h, err := balancer.Handler(upstreams)
	if err != nil {
		return err
	}
	return reference.ListenAndServe(ctx, h)
}
