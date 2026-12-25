// Package tunneldns looks up names through a tunnel (ADR-0023). The resolver of Go would
// read the settings, the search domains and the hosts file of the computer, and so tell
// it, and its DNS server, which sites are asked for.
package tunneldns

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

var (
	// ErrNoAddress reports a name that does not exist or has no address of the kind.
	ErrNoAddress = errors.New("the name has no address")
	// ErrSilent reports that no DNS server gave a useful answer.
	ErrSilent = errors.New("no DNS server in the tunnel answered")
)

const (
	rounds = 2
	// waitFor is how long one server has for its answer.
	waitFor = 3 * time.Second
	// maxPacket is the largest answer without TCP, as no larger one is asked for.
	maxPacket = 512
	port      = 53
)

// Resolver asks the DNS servers of a tunnel.
type Resolver struct {
	// Servers are asked in this order, beginning with the last one that answered.
	Servers []netip.Addr
	// Dial connects through the tunnel; network is udp or tcp.
	Dial func(ctx context.Context, network string, address netip.AddrPort) (net.Conn, error)

	good atomic.Int64
}

// Lookup returns the IPv4 or the IPv6 addresses of a name.
func (r *Resolver) Lookup(ctx context.Context, host string, six bool) ([]netip.Addr, error) {
	kind := dnsmessage.TypeA
	if six {
		kind = dnsmessage.TypeAAAA
	}
	name, err := dnsmessage.NewName(strings.TrimSuffix(host, ".") + ".")
	if err != nil {
		return nil, ErrNoAddress
	}
	question := dnsmessage.Question{Name: name, Type: kind, Class: dnsmessage.ClassINET}
	for range rounds {
		first := int(r.good.Load())
		for i := range r.Servers {
			at := (first + i) % len(r.Servers)
			found, err := r.ask(ctx, r.Servers[at], question)
			switch {
			case errors.Is(ctx.Err(), context.Canceled):
				return nil, ctx.Err()
			case ctx.Err() != nil:
				return nil, fmt.Errorf("%w: %w", ErrSilent, ctx.Err())
			}
			if err == nil || errors.Is(err, ErrNoAddress) {
				r.good.Store(int64(at))
				return found, err
			}
		}
	}
	return nil, ErrSilent
}

// ask puts a question to one server, again over TCP when the answer is too long.
func (r *Resolver) ask(ctx context.Context, server netip.Addr, question dnsmessage.Question) ([]netip.Addr, error) {
	ctx, cancel := context.WithTimeout(ctx, waitFor)
	defer cancel()
	id, query, err := pack(question)
	if err != nil {
		return nil, ErrNoAddress // a label that is too long
	}
	for _, network := range []string{"udp", "tcp"} {
		message, err := r.exchange(ctx, network, server, id, query, question)
		if err != nil {
			return nil, err
		}
		if message.Truncated && network == "udp" {
			continue
		}
		return addresses(message, question.Type)
	}
	return nil, ErrSilent
}

func pack(question dnsmessage.Question) (id uint16, query []byte, err error) {
	var random [2]byte
	if _, err := rand.Read(random[:]); err != nil {
		return 0, nil, err
	}
	id = binary.BigEndian.Uint16(random[:])
	message := dnsmessage.Message{Header: dnsmessage.Header{ID: id, RecursionDesired: true}, Questions: []dnsmessage.Question{question}}
	query, err = message.Pack()
	return id, query, err
}

func (r *Resolver) exchange(ctx context.Context, network string, server netip.Addr, id uint16, query []byte, question dnsmessage.Question) (dnsmessage.Message, error) {
	conn, err := r.Dial(ctx, network, netip.AddrPortFrom(server, port))
	if err != nil {
		return dnsmessage.Message{}, err
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	if network == "tcp" {
		size := binary.BigEndian.AppendUint16(nil, uint16(len(query))) // #nosec G115 -- one question
		query = append(size, query...)
	}
	if _, err := conn.Write(query); err != nil {
		return dnsmessage.Message{}, err
	}
	for {
		answer, err := receive(conn, network)
		if err != nil {
			return dnsmessage.Message{}, err
		}
		var message dnsmessage.Message
		if message.Unpack(answer) == nil && message.Response && message.ID == id && sameQuestion(message.Questions, question) {
			return message, nil
		}
	}
}

func receive(conn net.Conn, network string) ([]byte, error) {
	if network == "udp" {
		packet := make([]byte, maxPacket)
		n, err := conn.Read(packet)
		return packet[:n], err
	}
	var size [2]byte
	if _, err := io.ReadFull(conn, size[:]); err != nil {
		return nil, err
	}
	answer := make([]byte, binary.BigEndian.Uint16(size[:]))
	_, err := io.ReadFull(conn, answer)
	return answer, err
}

func sameQuestion(got []dnsmessage.Question, want dnsmessage.Question) bool {
	return len(got) == 1 && got[0].Type == want.Type && got[0].Class == want.Class &&
		strings.EqualFold(got[0].Name.String(), want.Name.String())
}

// addresses takes the addresses out of an answer. The server has followed the aliases.
func addresses(message dnsmessage.Message, kind dnsmessage.Type) ([]netip.Addr, error) {
	switch message.RCode {
	case dnsmessage.RCodeSuccess:
	case dnsmessage.RCodeNameError:
		return nil, ErrNoAddress
	default:
		return nil, ErrSilent // it answered, but cannot help
	}
	var found []netip.Addr
	for _, answer := range message.Answers {
		if answer.Header.Type != kind {
			continue
		}
		switch body := answer.Body.(type) {
		case *dnsmessage.AResource:
			found = append(found, netip.AddrFrom4(body.A))
		case *dnsmessage.AAAAResource:
			found = append(found, netip.AddrFrom16(body.AAAA))
		}
	}
	if len(found) == 0 {
		return nil, ErrNoAddress
	}
	return slices.Compact(found), nil
}
