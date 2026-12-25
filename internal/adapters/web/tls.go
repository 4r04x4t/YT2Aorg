package web

import (
	"crypto/tls"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"
)

// certificateEvery is the shortest time between two looks at the files.
const certificateEvery = time.Minute

// Certificate is a pair of PEM files that is read again when it changes, so
// that a renewed certificate needs no restart.
type Certificate struct {
	certFile, keyFile string
	logger            *slog.Logger
	now               func() time.Time

	mu      sync.Mutex
	current *tls.Certificate
	checked time.Time
	changed [2]time.Time
}

// LoadCertificate reads the pair.
func LoadCertificate(certFile, keyFile string, logger *slog.Logger) (*Certificate, error) {
	c := &Certificate{certFile: certFile, keyFile: keyFile, logger: logger, now: time.Now}
	c.checked = c.now()
	if err := c.load(); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Certificate) load() error {
	changed, err := c.times()
	if err != nil {
		return err
	}
	pair, err := tls.LoadX509KeyPair(c.certFile, c.keyFile)
	if err != nil {
		return fmt.Errorf("load the certificate of the web interface: %w", err)
	}
	c.current, c.changed = &pair, changed
	return nil
}

func (c *Certificate) times() (changed [2]time.Time, err error) {
	for at, name := range []string{c.certFile, c.keyFile} {
		info, err := os.Stat(name)
		if err != nil {
			return changed, fmt.Errorf("load the certificate of the web interface: %w", err)
		}
		changed[at] = info.ModTime()
	}
	return changed, nil
}

// get returns the newest usable pair. A pair that cannot be used, for example
// while its files are being replaced, leaves the old one in place.
func (c *Certificate) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.now().Sub(c.checked) < certificateEvery {
		return c.current, nil
	}
	c.checked = c.now()
	changed, err := c.times()
	if err == nil && changed != c.changed {
		err = c.load()
	}
	if err != nil && c.logger != nil {
		c.logger.Error("the new certificate cannot be used; the web interface keeps the old one", "error", err)
	}
	return c.current, nil
}

func (c *Certificate) config() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: c.get}
}
