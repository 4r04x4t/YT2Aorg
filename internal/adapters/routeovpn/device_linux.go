package routeovpn

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const (
	// Settings of a device in include/uapi/linux/ip.h, which x/sys does not name.
	confForwarding, confReversePath = 1, 8
	// looseReversePath accepts answers from addresses that are reached another way, as all
	// sites are, as long as there is any way to them.
	looseReversePath = 2
	netlinkTimeout   = 5 * time.Second
	// aliveAfter and aliveEvery let the kernel ask whether the other side of a silent
	// connection is there, and unansweredFor bounds how long it may owe an answer.
	aliveAfter    = 30 * time.Second
	aliveEvery    = 5 * time.Second
	aliveCount    = 4
	unansweredFor = 45 * time.Second
)

// raise gives the device of openvpn its address and brings it up. It changes nothing but
// this device, which vanishes with openvpn: no route is added, no traffic is passed on
// from it, and it never carries IPv6 when mtu is at most deviceLimit.
func raise(name string, address netip.Addr, mtu int) error {
	device, err := net.InterfaceByName(name)
	if err != nil {
		return fmt.Errorf("find the device: %w", err)
	}
	index := uint32(device.Index) // #nosec G115 -- the kernel counts in 32 bits
	link := func(flags, change uint32, more ...byte) error {
		// struct ifinfomsg
		body := binary.NativeEndian.AppendUint32([]byte{unix.AF_UNSPEC, 0, 0, 0}, index)
		body = binary.NativeEndian.AppendUint32(binary.NativeEndian.AppendUint32(body, flags), change)
		return netlink(unix.RTM_NEWLINK, 0, append(body, more...))
	}
	filter := uint32(looseReversePath)
	// The kernel counts the higher value of the device and of the whole computer. A strict
	// computer stays so everywhere else, and one without the check needs none here.
	if whole, err := os.ReadFile("/proc/sys/net/ipv4/conf/all/rp_filter"); err == nil && strings.TrimSpace(string(whole)) == "0" {
		filter = 0
	}
	number := func(value uint32) []byte { return binary.NativeEndian.AppendUint32(nil, value) }
	settings := attribute(unix.IFLA_AF_SPEC, attribute(unix.AF_INET, attribute(unix.IFLA_INET_CONF,
		append(attribute(confForwarding, number(0)), attribute(confReversePath, number(filter))...))))
	more := append(attribute(unix.IFLA_MTU, number(uint32(mtu))), settings...) // #nosec G115 -- below deviceLimit
	if err := link(0, 0, more...); err != nil {
		return fmt.Errorf("set the size of packets: %w", err)
	}
	// struct ifaddrmsg. The whole length as prefix leads to no route for a network.
	body := binary.NativeEndian.AppendUint32([]byte{unix.AF_INET, 32, 0, unix.RT_SCOPE_UNIVERSE}, index)
	body = append(body, attribute(unix.IFA_LOCAL, address.AsSlice())...)
	body = append(body, attribute(unix.IFA_FLAGS, number(unix.IFA_F_NOPREFIXROUTE))...)
	if err := netlink(unix.RTM_NEWADDR, unix.NLM_F_CREATE|unix.NLM_F_EXCL, body); err != nil {
		return fmt.Errorf("set the address: %w", err)
	}
	if err := link(unix.IFF_UP, unix.IFF_UP); err != nil {
		return fmt.Errorf("bring it up: %w", err)
	}
	return nil
}

// attribute packs a value as rtnetlink(7) wants it, filled up to four bytes.
func attribute(kind uint16, value []byte) []byte {
	packed := binary.NativeEndian.AppendUint16(nil, uint16(unix.SizeofRtAttr+len(value))) // #nosec G115 -- short values
	packed = append(binary.NativeEndian.AppendUint16(packed, kind), value...)
	return append(packed, make([]byte, (4-len(packed)%4)%4)...)
}

// netlink sends one change to the kernel and waits for its answer.
func netlink(kind, flags uint16, body []byte) error {
	socket, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(socket) }()
	limit := unix.NsecToTimeval(netlinkTimeout.Nanoseconds())
	if err := unix.SetsockoptTimeval(socket, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &limit); err != nil {
		return err
	}
	message := binary.NativeEndian.AppendUint32(nil, uint32(unix.SizeofNlMsghdr+len(body))) // #nosec G115 -- short
	message = binary.NativeEndian.AppendUint16(message, kind)
	message = binary.NativeEndian.AppendUint16(message, unix.NLM_F_REQUEST|unix.NLM_F_ACK|flags)
	message = append(message, make([]byte, 8)...) // sequence and sender
	kernel := &unix.SockaddrNetlink{Family: unix.AF_NETLINK}
	if err := unix.Sendto(socket, append(message, body...), 0, kernel); err != nil {
		return err
	}
	answer := make([]byte, 4096)
	n, _, err := unix.Recvfrom(socket, answer, 0)
	if err != nil {
		return err
	}
	// struct nlmsgerr begins with a negative number, or 0 for a success.
	if n < unix.SizeofNlMsghdr+4 || binary.NativeEndian.Uint16(answer[4:]) != unix.NLMSG_ERROR {
		return errors.New("the kernel gave no answer")
	}
	if code := int32(binary.NativeEndian.Uint32(answer[unix.SizeofNlMsghdr:])); code != 0 { // #nosec G115 -- it is signed
		return unix.Errno(-code)
	}
	return nil
}

// dialVia connects through one device only. When the device is gone, this fails: the
// kernel never takes another one.
func dialVia(ctx context.Context, device, network string, address netip.AddrPort) (net.Conn, error) {
	dialer := net.Dialer{
		KeepAliveConfig: net.KeepAliveConfig{Enable: true, Idle: aliveAfter, Interval: aliveEvery, Count: aliveCount},
		ControlContext: func(_ context.Context, _, _ string, raw syscall.RawConn) error {
			var failure error
			err := raw.Control(func(fd uintptr) {
				failure = unix.BindToDevice(int(fd), device)
				if failure == nil && network == "tcp" {
					failure = unix.SetsockoptInt(int(fd), unix.IPPROTO_TCP, unix.TCP_USER_TIMEOUT, int(unansweredFor.Milliseconds()))
				}
			})
			return errors.Join(err, failure)
		},
	}
	return dialer.DialContext(ctx, network+"4", address.String())
}
