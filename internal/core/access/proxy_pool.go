package access

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/4r04x4t/YT2Aorg/internal/core/domain"
)

// ErrNoHealthyProxy reports that a filter has no enabled proxy outside cooldown.
var ErrNoHealthyProxy = errors.New("no healthy proxy is available")

type proxyStore interface {
	ListProxies(context.Context, domain.ProxyFilter) ([]domain.Proxy, error)
	SetProxyHealth(context.Context, string, int64, time.Time) error
}

// ProxyPool selects healthy proxies round-robin and pins each job while its
// selected proxy remains healthy.
type ProxyPool struct {
	Store    proxyStore
	Now      func() time.Time
	Cooldown time.Duration

	mu          sync.Mutex
	cursor      map[string]int
	sticky      map[string]string
	avoid       map[string]string
	failedUntil map[string]time.Time
}

// Select returns a healthy proxy, preserving a job's prior choice when possible.
func (p *ProxyPool) Select(ctx context.Context, filter domain.ProxyFilter, jobID string) (domain.Proxy, error) {
	return p.SelectAvoid(ctx, filter, jobID, "")
}

// SelectAvoid prefers a different proxy from avoidID when alternatives exist.
func (p *ProxyPool) SelectAvoid(ctx context.Context, filter domain.ProxyFilter, jobID, avoidID string) (domain.Proxy, error) {
	if p.Store == nil {
		return domain.Proxy{}, errors.New("proxy pool store is unavailable")
	}
	if !domain.ValidAccessOwner(filter.UserID) {
		return domain.Proxy{}, errors.New("proxy selection requires an owner")
	}
	now := time.Now()
	if p.Now != nil {
		now = p.Now()
	}
	proxies, err := p.Store.ListProxies(ctx, filter)
	if err != nil {
		return domain.Proxy{}, err
	}
	proxies = scopedProxies(proxies, filter)
	sort.Slice(proxies, func(i, j int) bool { return proxies[i].ID < proxies[j].ID })
	key := proxyFilterKey(filter)
	stickyKey := key + "\x00" + jobID
	p.mu.Lock()
	defer p.mu.Unlock()
	healthy := p.healthyProxies(proxies, now)
	if len(healthy) == 0 {
		return domain.Proxy{}, ErrNoHealthyProxy
	}
	if avoidID == "" {
		avoidID = p.avoid[stickyKey]
	}
	if jobID != "" {
		if selected, ok := p.stickyProxy(healthy, stickyKey); ok {
			if len(healthy) == 1 || selected.ID != avoidID {
				return selected, nil
			}
		}
	}
	if p.cursor == nil {
		p.cursor = make(map[string]int)
	}
	selected := p.nextProxy(healthy, key, avoidID)
	if jobID != "" {
		if p.sticky == nil {
			p.sticky = make(map[string]string)
		}
		p.sticky[stickyKey] = selected.ID
		delete(p.avoid, stickyKey)
	}
	return selected, nil
}

func scopedProxies(proxies []domain.Proxy, filter domain.ProxyFilter) []domain.Proxy {
	scoped := proxies[:0]
	for _, proxy := range proxies {
		if proxy.UserID != filter.UserID {
			continue
		}
		if proxy.Site != "" && proxy.Site != filter.Site {
			continue
		}
		if proxy.ChannelID != "" && proxy.ChannelID != filter.ChannelID {
			continue
		}
		scoped = append(scoped, proxy)
	}
	return scoped
}

func (p *ProxyPool) healthyProxies(proxies []domain.Proxy, now time.Time) []domain.Proxy {
	healthy := make([]domain.Proxy, 0, len(proxies))
	for _, proxy := range proxies {
		if proxy.Enabled && !proxy.CooldownUntil.After(now) && !p.failedUntil[proxy.ID].After(now) {
			healthy = append(healthy, proxy)
		}
	}
	return healthy
}

func (p *ProxyPool) stickyProxy(proxies []domain.Proxy, key string) (domain.Proxy, bool) {
	selected := p.sticky[key]
	for _, proxy := range proxies {
		if proxy.ID == selected && selected != "" {
			return proxy, true
		}
	}
	return domain.Proxy{}, false
}

func (p *ProxyPool) nextProxy(proxies []domain.Proxy, key, avoid string) domain.Proxy {
	index := p.cursor[key] % len(proxies)
	if len(proxies) > 1 && proxies[index].ID == avoid {
		index = (index + 1) % len(proxies)
	}
	selected := proxies[index]
	p.cursor[key] = (index + 1) % len(proxies)
	return selected
}

// TryPin remembers a preferred proxy unless this job just failed with it.
func (p *ProxyPool) TryPin(filter domain.ProxyFilter, jobID, proxyID string) bool {
	if jobID == "" {
		return true
	}
	key := proxyFilterKey(filter) + "\x00" + jobID
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.avoid[key] == proxyID {
		return false
	}
	if p.sticky == nil {
		p.sticky = make(map[string]string)
	}
	p.sticky[key] = proxyID
	return true
}

// MarkFailure cools down a proxy so subsequent selection fails over.
func (p *ProxyPool) MarkFailure(ctx context.Context, proxy domain.Proxy) error {
	if p.Store == nil {
		return errors.New("proxy pool store is unavailable")
	}
	cooldown := p.Cooldown
	if cooldown <= 0 {
		cooldown = 5 * time.Minute
	}
	now := time.Now()
	if p.Now != nil {
		now = p.Now()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	until := now.Add(cooldown)
	if err := p.Store.SetProxyHealth(ctx, proxy.ID, proxy.UserID, until); err != nil {
		return err
	}
	if p.failedUntil == nil {
		p.failedUntil = make(map[string]time.Time)
	}
	p.failedUntil[proxy.ID] = until
	for key, id := range p.sticky {
		if id == proxy.ID {
			if p.avoid == nil {
				p.avoid = make(map[string]string)
			}
			p.avoid[key] = id
			delete(p.sticky, key)
		}
	}
	return nil
}

// EffectiveCooldown includes successful health updates made after a store read.
func (p *ProxyPool) EffectiveCooldown(proxy domain.Proxy) time.Time {
	p.mu.Lock()
	defer p.mu.Unlock()
	if until := p.failedUntil[proxy.ID]; until.After(proxy.CooldownUntil) {
		return until
	}
	return proxy.CooldownUntil
}

func proxyFilterKey(filter domain.ProxyFilter) string {
	return filter.Site + "\x00" + filter.ChannelID + "\x00" + strconv.FormatInt(filter.UserID, 10)
}
