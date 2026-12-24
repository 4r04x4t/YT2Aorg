package urlcheck

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

func TestCheckerAllowsKnownVideoHostsWithoutPreflight(t *testing.T) {
	t.Parallel()

	lookups := 0
	checker := New(
		WithLookup(func(context.Context, string, string) ([]netip.Addr, error) {
			lookups++
			return nil, errors.New("should not resolve")
		}),
		WithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("should not request")
		})),
	)
	for _, raw := range []string{
		"https://youtu.be/jNQXAC9IVZw",
		"https://www.youtube.com/@example/live",
		"https://player.vimeo.com/video/123",
	} {
		if err := checker.Validate(t.Context(), raw, false); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
	}
	if lookups != 0 {
		t.Fatalf("known hosts caused %d lookups", lookups)
	}
}

func TestCheckerRejectsNonPublicTargets(t *testing.T) {
	t.Parallel()

	lookup := func(_ context.Context, _, host string) ([]netip.Addr, error) {
		switch host {
		case "private.example":
			return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
		case "mixed.example":
			return []netip.Addr{
				netip.MustParseAddr("8.8.8.8"),
				netip.MustParseAddr("169.254.169.254"),
			}, nil
		default:
			return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
		}
	}
	checker := New(WithLookup(lookup))
	for _, raw := range []string{
		"http://127.0.0.1/admin",
		"http://169.254.169.254/latest/meta-data/",
		"http://0.0.0.0/",
		"http://[::1]/",
		"https://private.example/video",
		"https://mixed.example/video",
	} {
		if err := checker.Validate(t.Context(), raw, true); !errors.Is(err, domain.ErrUnsafeLink) {
			t.Errorf("%s: err = %v, want ErrUnsafeLink", raw, err)
		}
	}
}

func TestIsPublicSeesThroughAddressTranslation(t *testing.T) {
	t.Parallel()

	for raw, want := range map[string]bool{
		"8.8.8.8": true, "2606:4700::1111": true, "::ffff:8.8.8.8": true,
		// NAT64 and 6to4 lead to the IPv4 address inside.
		"64:ff9b::808:808": true, "64:ff9b::a9fe:a9fe": false, "64:ff9b::7f00:1": false, "64:ff9b::a00:1": false,
		"2002:808:808::1": true, "2002:7f00:1::": false, "2002:a9fe:a9fe::1": false,
		"::ffff:127.0.0.1": false, "::127.0.0.1": false, "::ffff:0:127.0.0.1": false, "0.1.2.3": false,
		"64:ff9b:1::a00:1": false, "2001::1": false, "100::1": false, "3fff::1": false, "fec0::1": false,
		"192.88.99.1": false, "fd00::1": false,
	} {
		if got := isPublic(netip.MustParseAddr(raw)); got != want {
			t.Errorf("isPublic(%s) = %t, want %t", raw, got, want)
		}
	}
}

func TestCheckerRestrictsGenericSitesToAdmins(t *testing.T) {
	t.Parallel()

	requests := 0
	checker := New(
		WithLookup(func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
		}),
		WithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
			requests++
			return &http.Response{
				StatusCode: http.StatusNoContent,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     make(http.Header),
			}, nil
		})),
	)
	if err := checker.Validate(t.Context(), "https://generic.example/video", false); !errors.Is(err, domain.ErrLinkNotAllowed) {
		t.Fatalf("normal user error = %v", err)
	}
	if requests != 0 {
		t.Fatalf("disallowed user made %d requests", requests)
	}
	if err := checker.Validate(t.Context(), "https://generic.example/video", true); err != nil {
		t.Fatalf("admin public link: %v", err)
	}
	if requests != 1 {
		t.Fatalf("admin requests = %d, want 1", requests)
	}
}

func TestCheckerCanAllowPublicGenericSites(t *testing.T) {
	t.Parallel()

	checker := New(
		WithAllowGeneric(true),
		WithLookup(func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
		}),
		WithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusNoContent,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     make(http.Header),
			}, nil
		})),
	)
	if err := checker.Validate(t.Context(), "https://generic.example/video", false); err != nil {
		t.Fatal(err)
	}
}

func TestCheckerRevalidatesRedirectTargets(t *testing.T) {
	t.Parallel()

	requests := 0
	checker := New(
		WithLookup(func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
		}),
		WithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
			requests++
			return &http.Response{
				StatusCode: http.StatusFound,
				Body:       io.NopCloser(strings.NewReader("")),
				Header: http.Header{
					"Location": {"http://127.0.0.1/admin"},
				},
			}, nil
		})),
	)
	err := checker.Validate(t.Context(), "https://public.example/video", true)
	if !errors.Is(err, domain.ErrUnsafeLink) {
		t.Fatalf("redirect error = %v", err)
	}
	if requests != 1 {
		t.Fatalf("redirect followed after rejection: %d requests", requests)
	}
}

func TestCheckerBoundsRedirectsAndProbeErrors(t *testing.T) {
	t.Parallel()

	redirects := New(
		WithLookup(func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
		}),
		WithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusFound,
				Body:       io.NopCloser(strings.NewReader("")),
				Header: http.Header{
					"Location": {"https://public.example/next"},
				},
			}, nil
		})),
	)
	if err := redirects.Validate(t.Context(), "https://public.example/start", true); !errors.Is(err, domain.ErrUnsafeLink) {
		t.Fatalf("redirect cap error = %v", err)
	}

	failed := New(
		WithLookup(func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
		}),
		WithTransport(roundTripFunc(func(*http.Request) (*http.Response, error) {
			return nil, errors.New("probe failed")
		})),
	)
	if err := failed.Validate(t.Context(), "https://public.example/fail", true); !errors.Is(err, domain.ErrUnsafeLink) {
		t.Fatalf("probe error = %v", err)
	}
}

func TestCheckerRevalidatesDNSAtDialTime(t *testing.T) {
	t.Parallel()

	var dialed string
	checker := New(
		WithLookup(func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
		}),
		WithDial(func(_ context.Context, _, address string) (net.Conn, error) {
			dialed = address
			left, right := net.Pipe()
			_ = right.Close()
			return left, nil
		}),
	)
	connection, err := checker.dialContext(t.Context(), "tcp", "public.example:443")
	if err != nil {
		t.Fatal(err)
	}
	_ = connection.Close()
	if dialed != "8.8.8.8:443" {
		t.Fatalf("dialed = %q", dialed)
	}

	private := New(WithLookup(func(context.Context, string, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
	}))
	if _, err := private.dialContext(t.Context(), "tcp", "rebound.example:443"); !errors.Is(err, domain.ErrUnsafeLink) {
		t.Fatalf("rebinding error = %v", err)
	}
}

func TestCheckerHandlesInvalidResolutionAndDialing(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		lookup LookupFunc
		host   string
	}{
		{"empty host", nil, ""},
		{"local host", nil, "printer.local"},
		{"lookup error", func(context.Context, string, string) ([]netip.Addr, error) {
			return nil, errors.New("DNS failure")
		}, "broken.example"},
		{"empty answers", func(context.Context, string, string) ([]netip.Addr, error) {
			return nil, nil
		}, "empty.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checker := New(WithLookup(func(ctx context.Context, network, host string) ([]netip.Addr, error) {
				if tc.lookup == nil {
					return nil, errors.New("lookup should not run")
				}
				return tc.lookup(ctx, network, host)
			}))
			if _, err := checker.resolve(t.Context(), tc.host); !errors.Is(err, domain.ErrUnsafeLink) {
				t.Fatalf("resolve error = %v", err)
			}
		})
	}
	if err := New().checkHost(t.Context(), "ftp://example.test/video"); !errors.Is(err, domain.ErrUnsafeLink) {
		t.Fatalf("scheme error = %v", err)
	}
	if knownVideoHost("://bad") {
		t.Fatal("invalid URL classified as a known host")
	}

	checker := New(
		WithLookup(func(context.Context, string, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
		}),
		WithDial(func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("connection refused")
		}),
	)
	if _, err := checker.dialContext(t.Context(), "not-an-address", "invalid"); !errors.Is(err, domain.ErrUnsafeLink) {
		t.Fatalf("invalid dial error = %v", err)
	}
	if _, err := checker.dialContext(t.Context(), "tcp", "public.example:443"); !errors.Is(err, domain.ErrUnsafeLink) {
		t.Fatalf("failed dial error = %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}
