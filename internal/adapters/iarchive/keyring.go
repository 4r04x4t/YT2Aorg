package iarchive

import "sync"

// maxOldKeys is how many replaced key pairs are still removed from error texts.
const maxOldKeys = 10

// keyring holds the access keys of a Client, which can be replaced while
// requests are running. Every request takes one copy, so that it never mixes an
// old and a new key.
type keyring struct {
	mu    sync.RWMutex
	creds Credentials
	// old are earlier keys: the answer to a request that is still running can
	// name them.
	old []Credentials
}

func newKeyring(creds Credentials) *keyring { return &keyring{creds: creds} }

func (k *keyring) get() Credentials {
	k.mu.RLock()
	defer k.mu.RUnlock()
	return k.creds
}

func (k *keyring) set(creds Credentials) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.old = append(k.old, k.creds)
	k.old = k.old[max(len(k.old)-maxOldKeys, 0):]
	k.creds = creds
}

// secrets lists every key that must not appear in a text.
func (k *keyring) secrets() []string {
	k.mu.RLock()
	defer k.mu.RUnlock()
	var secrets []string
	for _, creds := range append([]Credentials{k.creds}, k.old...) {
		secrets = append(secrets, creds.SecretKey, creds.AccessKey)
	}
	return secrets
}

// UseCredentials replaces the access keys for all further requests. One that is
// being sent keeps the old keys.
func (c *Client) UseCredentials(creds Credentials) { c.keys.set(creds) }
