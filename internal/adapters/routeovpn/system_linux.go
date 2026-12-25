package routeovpn

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// thisSystem is Linux.
type thisSystem struct{}

func (thisSystem) missing() domain.RouteProblem {
	tun, err := os.OpenFile("/dev/net/tun", os.O_RDWR, 0)
	if err != nil {
		return domain.RouteTunMissing
	}
	_ = tun.Close()
	if !mayManageNetwork() {
		return domain.RouteRightMissing
	}
	// Other programs that this one starts would get the right, too.
	if shared, err := unix.PrctlRetInt(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_IS_SET, unix.CAP_NET_ADMIN, 0, 0); err == nil && shared != 0 {
		return domain.RouteRightShared
	}
	// The systemd unit forbids this kind of socket when only a part of the drop-in is there.
	socket, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return domain.RouteDeviceFailed
	}
	_ = unix.Close(socket)
	return mayBind()
}

// mayManageNetwork reports whether the program has CAP_NET_ADMIN.
func mayManageNetwork() bool {
	header := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var data [2]unix.CapUserData
	return unix.Capget(&header, &data[0]) == nil && data[0].Effective&(1<<unix.CAP_NET_ADMIN) != 0
}

// mayBind tries to bind a socket to a device, which needs another right before Linux 5.7.
func mayBind() domain.RouteProblem {
	socket, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return domain.RouteDeviceFailed
	}
	defer func() { _ = unix.Close(socket) }()
	if err := unix.BindToDevice(socket, "lo"); errors.Is(err, unix.EPERM) {
		return domain.RouteKernelOld
	}
	return ""
}

func (thisSystem) prepare(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		AmbientCaps: []uintptr{unix.CAP_NET_ADMIN},
		Setpgid:     true, // Ctrl-C ends this program, which then ends openvpn in good order
	}
}

func (thisSystem) raise(device string, address netip.Addr, mtu int) error {
	return raise(device, address, mtu)
}

func (thisSystem) dial(ctx context.Context, device, network string, address netip.AddrPort) (net.Conn, error) {
	return dialVia(ctx, device, network, address)
}

func (thisSystem) exists(device string) bool {
	_, err := net.InterfaceByName(device)
	return err == nil
}

// taken reports whether the computer has the address itself, has a route of its own to it
// besides the default one, or asks it for names.
func (thisSystem) taken(address netip.Addr) bool {
	interfaces, err := net.Interfaces()
	if err != nil {
		return true
	}
	for _, one := range interfaces {
		if strings.HasPrefix(one.Name, devicePrefix) {
			continue // another VPN: their sockets are bound to one of the two
		}
		addresses, err := one.Addrs()
		if err != nil {
			return true
		}
		for _, own := range addresses {
			if network, ok := own.(*net.IPNet); ok && network.Contains(address.AsSlice()) {
				return true
			}
		}
	}
	routes, err := os.ReadFile("/proc/net/route")
	if err != nil || routed(string(routes), address) {
		return true
	}
	for _, path := range []string{"/etc/resolv.conf", "/run/systemd/resolve/resolv.conf"} {
		text, _ := os.ReadFile(path) // #nosec G304 -- a fixed list; most computers have only the first
		if slices.Contains(resolvers(string(text)), address) {
			return true
		}
	}
	return false
}

// routed looks for a route to an address in the text of /proc/net/route. A default route,
// also one in two halves, does not count.
func routed(text string, address netip.Addr) bool {
	const target, mask = 1, 7
	for line := range strings.Lines(text) {
		fields := strings.Fields(line)
		if len(fields) <= mask {
			continue
		}
		numbers := [2]uint32{}
		for i, field := range []string{fields[target], fields[mask]} {
			raw, err := hex.DecodeString(field)
			if err != nil || len(raw) != 4 {
				break // the headline
			}
			// The kernel writes the number in memory, which begins with the first byte.
			slices.Reverse(raw)
			if binary.NativeEndian.Uint16([]byte{1, 0}) != 1 {
				slices.Reverse(raw)
			}
			numbers[i] = binary.BigEndian.Uint32(raw)
		}
		four := address.As4()
		if wide := uint32(1) << 31; numbers[1] > wide && binary.BigEndian.Uint32(four[:])&numbers[1] == numbers[0] {
			return true
		}
	}
	return false
}

func resolvers(text string) (found []netip.Addr) {
	for line := range strings.Lines(text) {
		if fields := strings.Fields(line); len(fields) > 1 && fields[0] == "nameserver" {
			if address, err := netip.ParseAddr(fields[1]); err == nil {
				found = append(found, address)
			}
		}
	}
	return found
}

// KeepRights takes the right to change the network, which systemd can give to a service,
// away from everything that this program starts. Only openvpn gets it again. The program
// keeps it for itself. It has to be called before anything is started.
func KeepRights() error {
	set, err := unix.PrctlRetInt(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_IS_SET, unix.CAP_NET_ADMIN, 0, 0)
	if err != nil || set == 0 {
		return nil // there is nothing to take away
	}
	_, _, code := syscall.AllThreadsSyscall6(unix.SYS_PRCTL, unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_CLEAR_ALL, 0, 0, 0, 0)
	if code != 0 {
		return code
	}
	return nil
}
