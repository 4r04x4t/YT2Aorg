//go:build !linux

package routeovpn

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os/exec"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

var errOnlyLinux = errors.New("OpenVPN routes need Linux")

// thisSystem cannot bind a connection to a device without a route.
type thisSystem struct{}

func (thisSystem) missing() domain.RouteProblem        { return domain.RouteLinuxOnly }
func (thisSystem) prepare(*exec.Cmd)                   {}
func (thisSystem) taken(netip.Addr) bool               { return true }
func (thisSystem) raise(string, netip.Addr, int) error { return errOnlyLinux }
func (thisSystem) exists(string) bool                  { return false }
func (thisSystem) dial(context.Context, string, string, netip.AddrPort) (net.Conn, error) {
	return nil, errOnlyLinux
}

// KeepRights does nothing here.
func KeepRights() error { return nil }
