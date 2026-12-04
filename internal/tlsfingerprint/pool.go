package tlsfingerprint

import (
	"container/list"
	"errors"
	"strings"
	"sync"
	"syscall"
	"time"
)

// DefaultPoolCapacity bounds how many per-account fingerprinted transports are
// retained simultaneously so high-churn tenant pools never leak sockets or RAM.
const DefaultPoolCapacity = 512

// PoolKey isolates fingerprinted transports by profile, egress proxy, trust
// root, and (when populated) account identity. Giving each account its own
// RoundTripper ensures distinct accounts never share a TCP socket, HTTP/2
// connection, or TLS ClientSessionCache ticket.
type PoolKey struct {
	Profile            string
	ProxyURL           string
	AccountKey         string
	PreferIPv4         bool
	InsecureSkipVerify bool
	CACertPath         string
	CACertStat         string
	// PublicOnly separates dial-time SSRF-guarded transports (used by
	// caller-controlled endpoints such as /api-call) from unguarded transports
	// so pooled HTTP/2 connections are never shared across trust boundaries.
	PublicOnly bool
}

type poolEntry struct {
	key PoolKey
	rt  *RoundTripper
	err error
}

// Pool is a bounded LRU cache of fingerprinted RoundTrippers. Eviction triggers
// graceful CloseIdleConnections so in-flight SSE streams are never severed.
type Pool struct {
	capacity int
	mu       sync.Mutex
	items    map[PoolKey]*list.Element
	order    *list.List
}

// NewPool creates a bounded LRU transport pool. Zero or negative capacity uses
// DefaultPoolCapacity.
func NewPool(capacity int) *Pool {
	if capacity <= 0 {
		capacity = DefaultPoolCapacity
	}
	return &Pool{
		capacity: capacity,
		items:    make(map[PoolKey]*list.Element, min(capacity, 64)),
		order:    list.New(),
	}
}

var (
	defaultPoolOnce sync.Once
	defaultPoolInst *Pool
)

// DefaultPool returns the process-wide account-isolated transport pool shared
// across inference, model discovery, quota probes and OAuth refresh so one
// account reuses its own HTTP/2 connection and TLS session tickets across
// planes while staying strictly isolated from every other account.
func DefaultPool() *Pool {
	defaultPoolOnce.Do(func() {
		defaultPoolInst = NewPool(DefaultPoolCapacity)
	})
	return defaultPoolInst
}

// Get returns the cached RoundTripper for key or creates one via New.
// Construction failures are not cached permanently except via caller logging,
// allowing transient CA file fixes to recover cleanly.
func (p *Pool) Get(key PoolKey, dialTimeout time.Duration) (*RoundTripper, error) {
	return p.GetWithDialControl(key, dialTimeout, nil)
}

// GetWithDialControl returns the cached RoundTripper for key, applying
// dialControl when PublicOnly is set. PublicOnly and dialControl must match so
// guarded and unguarded transports never share a cache slot and a PublicOnly
// request fails closed if no DialControl is provided.
func (p *Pool) GetWithDialControl(key PoolKey, dialTimeout time.Duration, dialControl func(network, address string, c syscall.RawConn) error) (*RoundTripper, error) {
	if key.PublicOnly && dialControl == nil {
		return nil, errors.New("tlsfingerprint: PublicOnly requires a non-nil DialControl")
	}
	if !key.PublicOnly && dialControl != nil {
		return nil, errors.New("tlsfingerprint: DialControl requires PoolKey.PublicOnly")
	}
	key.Profile = NormalizeProfileName(key.Profile)
	if key.Profile == "" {
		key.Profile = DefaultProfile
	}
	key.ProxyURL = strings.TrimSpace(key.ProxyURL)
	key.AccountKey = strings.TrimSpace(key.AccountKey)
	key.CACertPath = strings.TrimSpace(key.CACertPath)

	p.mu.Lock()
	if elem, ok := p.items[key]; ok {
		p.order.MoveToFront(elem)
		entry := elem.Value.(*poolEntry)
		p.mu.Unlock()
		return entry.rt, entry.err
	}
	p.mu.Unlock()

	rt, err := New(Options{
		Profile:            key.Profile,
		ProxyURL:           key.ProxyURL,
		PreferIPv4:         key.PreferIPv4,
		DialTimeout:        dialTimeout,
		InsecureSkipVerify: key.InsecureSkipVerify,
		CACertPath:         key.CACertPath,
		DialControl:        dialControl,
	})
	if err != nil {
		return nil, err
	}

	var evicted *RoundTripper
	p.mu.Lock()
	if elem, ok := p.items[key]; ok {
		p.order.MoveToFront(elem)
		existing := elem.Value.(*poolEntry).rt
		p.mu.Unlock()
		// Close the losing duplicate built during a cold-start race.
		rt.CloseIdleConnections()
		return existing, nil
	}
	elem := p.order.PushFront(&poolEntry{key: key, rt: rt})
	p.items[key] = elem
	if p.order.Len() > p.capacity {
		back := p.order.Back()
		if back != nil {
			p.order.Remove(back)
			old := back.Value.(*poolEntry)
			delete(p.items, old.key)
			evicted = old.rt
		}
	}
	p.mu.Unlock()

	if evicted != nil {
		evicted.CloseIdleConnections()
	}
	return rt, nil
}

// Len returns the number of cached transports currently in the pool.
func (p *Pool) Len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.order.Len()
}

// Clear evicts all transports and closes their idle connections.
func (p *Pool) Clear() {
	p.mu.Lock()
	evicted := make([]*RoundTripper, 0, len(p.items))
	for _, elem := range p.items {
		if entry := elem.Value.(*poolEntry); entry.rt != nil {
			evicted = append(evicted, entry.rt)
		}
	}
	p.items = make(map[PoolKey]*list.Element)
	p.order.Init()
	p.mu.Unlock()

	for _, rt := range evicted {
		rt.CloseIdleConnections()
	}
}
