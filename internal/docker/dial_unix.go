//go:build unix

package docker

import (
	"context"
	"net"
	"strings"
)

func dialEngine(ctx context.Context, endpoint string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", strings.TrimPrefix(endpoint, "unix://"))
}
