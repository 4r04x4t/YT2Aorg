//go:build journeys && linux

package journeys

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/unix"
)

// publicAddress is where videos.example lives. The bot refuses links to
// private and loopback addresses, so this one must look public. It exists only
// on the loopback interface of the sandbox.
const publicAddress = "9.9.9.9"

// The names the sandbox knows. Every other name does not resolve.
const (
	archiveHost  = "archive.org"
	s3Host       = "s3.us.archive.org"
	youtubeHost  = "www.youtube.com"
	mediaHost    = "rr1---sn-journeys.googlevideo.com"
	imageHost    = "i.ytimg.com"
	telegramHost = "api.telegram.org"
	githubHost   = "github.com"
	siteHost     = "videos.example"
	// The next three belong to GitHub too: files, answers about releases, and
	// source archives.
	rawHost  = "raw.githubusercontent.com"
	apiHost  = "api.github.com"
	codeHost = "codeload.github.com"
)

func loopbackHosts() []string {
	return append([]string{
		archiveHost, s3Host, youtubeHost, "youtube.com", "youtu.be", mediaHost, imageHost, telegramHost,
		githubHost, rawHost, apiHost, codeHost,
	}, twitchHosts()...)
}

// enterSandbox completes the namespaces that runInSandbox created: a loopback
// interface, and files that make every program inside resolve the fake hosts
// and trust the fake certificates. dir holds the files of this journey.
func enterSandbox(dir string) error {
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("make mounts private: %w", err)
	}
	if err := unix.Mount("proc", "/proc", "proc", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		return fmt.Errorf("mount /proc: %w", err)
	}
	if err := raiseLoopback(); err != nil {
		return err
	}
	// Local services such as systemd-resolved answer over sockets, which a
	// network namespace does not cut off.
	for _, socketDir := range []string{"/run/systemd", "/run/dbus", "/run/nscd", "/run/avahi-daemon", "/run/user"} {
		if err := hide(socketDir); err != nil {
			return err
		}
	}
	if err := replaceSystemFiles(dir); err != nil {
		return err
	}
	return assertIsolated()
}

// raiseLoopback brings up the interface and adds the public-looking address.
func raiseLoopback() error {
	socket, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open control socket: %w", err)
	}
	defer func() { _ = unix.Close(socket) }()
	up, err := unix.NewIfreq("lo")
	if err != nil {
		return err
	}
	up.SetUint16(unix.IFF_UP | unix.IFF_RUNNING)
	if err := unix.IoctlIfreq(socket, unix.SIOCSIFFLAGS, up); err != nil {
		return fmt.Errorf("bring up loopback: %w", err)
	}
	extra, err := unix.NewIfreq("lo:1")
	if err != nil {
		return err
	}
	address := netip.MustParseAddr(publicAddress).As4()
	if err := extra.SetInet4Addr(address[:]); err != nil {
		return err
	}
	if err := unix.IoctlIfreq(socket, unix.SIOCSIFADDR, extra); err != nil {
		return fmt.Errorf("add %s to loopback: %w", publicAddress, err)
	}
	return nil
}

// hide covers a directory with an empty one.
func hide(dir string) error {
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err := unix.Mount("none", dir, "tmpfs", 0, "size=64k"); err != nil {
		return fmt.Errorf("hide %s: %w", dir, err)
	}
	return nil
}

// replaceSystemFiles puts files of the sandbox over those of the system.
func replaceSystemFiles(dir string) error {
	hosts := "127.0.0.1 localhost " + strings.Join(loopbackHosts(), " ") + "\n::1 localhost\n" +
		publicAddress + " " + siteHost + "\n"
	contents := map[string]string{
		"/etc/hosts":         hosts,
		"/etc/nsswitch.conf": "passwd: files\ngroup: files\nhosts: files\n",
		"/etc/resolv.conf":   "nameserver 127.0.0.1\noptions attempts:1 timeout:1\n",
	}
	for target, content := range contents {
		source := filepath.Join(dir, filepath.Base(target))
		if err := os.WriteFile(source, []byte(content), 0o644); err != nil { // #nosec G306 G703 -- the test's own directory, read by every user of the sandbox
			return err
		}
		if err := cover(source, target); err != nil {
			return err
		}
	}
	bundle, err := createAuthority(dir)
	if err != nil {
		return err
	}
	for _, target := range certificateFiles() {
		if err := cover(bundle, target); err != nil {
			return err
		}
	}
	return trustAuthority(dir, bundle)
}

// trustAuthority makes GnuTLS trust the fake certificates. On Arch and Fedora the
// installed ffmpeg asks p11-kit, which reads a directory instead of the files
// above.
func trustAuthority(dir, bundle string) error {
	certificates, err := os.ReadFile(bundle) // #nosec G304 -- written by this test
	if err != nil {
		return err
	}
	anchors := filepath.Join(dir, "anchors")
	if err := os.Mkdir(anchors, 0o755); err != nil { // #nosec G301 G703 -- the test's own directory, read by every user of the sandbox
		return err
	}
	if err := os.WriteFile(filepath.Join(anchors, "journeys.pem"), certificates, 0o644); err != nil { // #nosec G306 G703 -- as above
		return err
	}
	for _, target := range []string{"/etc/ca-certificates/trust-source/anchors", "/etc/pki/ca-trust/source/anchors"} {
		if err := cover(anchors, target); err != nil {
			return err
		}
	}
	return nil
}

// cover mounts source over target when there is such a file or directory.
func cover(source, target string) error {
	real, err := filepath.EvalSymlinks(target)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := unix.Mount(source, real, "", unix.MS_BIND, ""); err != nil {
		return fmt.Errorf("replace %s: %w", target, err)
	}
	return nil
}

// certificateFiles are the places where Go, OpenSSL and the Python that runs
// yt-dlp look for trusted certificates.
func certificateFiles() []string {
	files := []string{
		"/etc/ssl/certs/ca-certificates.crt",
		"/etc/pki/tls/certs/ca-bundle.crt",
		"/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem",
		"/etc/ssl/ca-bundle.pem",
		"/etc/pki/tls/cacert.pem",
		"/etc/ssl/cert.pem",
	}
	if own := certifiFile(); own != "" {
		files = append(files, own)
	}
	var unique []string
	for _, file := range files {
		if real, err := filepath.EvalSymlinks(file); err == nil && !slices.Contains(unique, real) {
			unique = append(unique, real)
		}
	}
	return unique
}

// certifiFile returns the certificates that yt-dlp brings along when it runs
// as a Python script, or "". A standalone yt-dlp has them built in; the
// journeys then fail with a certificate error, and README.md says what to do.
func certifiFile() string {
	tool, err := exec.LookPath("yt-dlp")
	if err != nil {
		return ""
	}
	head := make([]byte, 256)
	file, err := os.Open(tool) // #nosec G304 -- the installed yt-dlp
	if err != nil {
		return ""
	}
	n, _ := file.Read(head)
	_ = file.Close()
	line, _, _ := strings.Cut(string(head[:n]), "\n")
	python := strings.Fields(strings.TrimPrefix(line, "#!"))
	if !strings.HasPrefix(line, "#!") || len(python) == 0 {
		return ""
	}
	args := append(python[1:], "-c", "import certifi; print(certifi.where())")
	out, err := exec.Command(python[0], args...).Output() // #nosec G204 -- the interpreter of yt-dlp
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// assertIsolated proves that nothing in here can reach another computer. It
// sends no packet: connecting a UDP socket only asks the kernel for a route.
func assertIsolated() error {
	interfaces, err := net.Interfaces()
	if err != nil {
		return err
	}
	for _, i := range interfaces {
		if i.Flags&net.FlagUp != 0 && i.Flags&net.FlagLoopback == 0 {
			return fmt.Errorf("the network interface %s is up", i.Name)
		}
	}
	for _, address := range []string{"1.1.1.1:53", "207.241.224.2:443", "[2606:4700:4700::1111]:53"} {
		connection, err := net.Dial("udp", address)
		if err == nil {
			_ = connection.Close()
			return fmt.Errorf("there is a route to %s", address)
		}
		if !errors.Is(err, unix.ENETUNREACH) && !errors.Is(err, unix.EADDRNOTAVAIL) {
			return fmt.Errorf("unexpected answer for a route to %s: %w", address, err)
		}
	}
	return assertNames()
}

// assertNames checks that the fake hosts stay inside and that nothing else
// resolves, for Go and for the C library that Python uses.
func assertNames() error {
	for _, host := range append(loopbackHosts(), siteHost) {
		addresses, err := net.LookupHost(host)
		if err != nil {
			return err
		}
		for _, address := range addresses {
			if ip := net.ParseIP(address); !ip.IsLoopback() && address != publicAddress {
				return fmt.Errorf("%s resolves to %s", host, address)
			}
		}
	}
	const unknown = "journeys-must-not-resolve.example.org"
	if addresses, err := net.LookupHost(unknown); err == nil {
		return fmt.Errorf("%s resolves to %v", unknown, addresses)
	}
	if getent, err := exec.LookPath("getent"); err == nil {
		out, err := exec.Command(getent, "ahosts", archiveHost).Output() // #nosec G204 -- fixed name
		if err != nil {
			return fmt.Errorf("getent: %w", err)
		}
		if !strings.HasPrefix(string(out), "127.0.0.1 ") {
			return fmt.Errorf("the C library resolves %s to %s", archiveHost, out)
		}
	}
	return nil
}
