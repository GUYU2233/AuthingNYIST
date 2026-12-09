//go:build !darwin

package directnet

import (
	"context"
	"net"
)

func physicalLookup(ctx context.Context, host string, _ []Interface) ([]net.IPAddr, error) {
	return net.DefaultResolver.LookupIPAddr(ctx, host)
}
