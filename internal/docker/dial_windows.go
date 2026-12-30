package docker

import (
	"context"
	"net"
	"strings"

	"github.com/Microsoft/go-winio"
)

func dialEngine(ctx context.Context, endpoint string) (net.Conn, error) {
	pipe := strings.ReplaceAll(strings.TrimPrefix(endpoint, "npipe://"), "/", `\`)
	return winio.DialPipeContext(ctx, pipe)
}
