package tdp

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"sync"
	"time"
)

type SessionID [16]byte

var (
	ErrRegistryConfig = errors.New("tdp: invalid registry configuration")
	ErrRegistryFull   = errors.New("tdp: session limit reached")
	ErrSessionMissing = errors.New("tdp: session unavailable")
)

type registeredSession struct {
	session   *Session
	path      *Attachment
	deadline  time.Time
	transport Transport
	openedAt  time.Time
	released  chan struct{}
}

// Registry owns registered sessions. Adapters must release paths through
// Registry.Detach and terminate sessions through Registry.End.
type Registry struct {
	mu       sync.Mutex
	sessions map[SessionID]*registeredSession
	limit    int
	grace    time.Duration
	now      func() time.Time
	observe  func(PathEvent)
	stats    PathStats
}

func NewRegistry(limit int, grace time.Duration) (*Registry, error) {
	return NewObservedRegistry(limit, grace, nil)
}

// NewObservedRegistry reports path events after releasing registry locks.
// The observer may be called concurrently and should return promptly.
func NewObservedRegistry(limit int, grace time.Duration, observe func(PathEvent)) (*Registry, error) {
	if limit <= 0 || grace <= 0 {
		return nil, ErrRegistryConfig
	}
	return &Registry{
		sessions: make(map[SessionID]*registeredSession),
		limit:    limit,
		grace:    grace,
		now:      time.Now,
		observe:  observe,
	}, nil
}

// Open takes ownership of backend on success only. The caller must verify
// the peer certificate and authorize the route before calling Open.
func (r *Registry) Open(peer [32]byte, backend net.Conn) (SessionID, *Attachment, error) {
	if backend == nil {
		return SessionID{}, nil, ErrRegistryConfig
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if len(r.sessions) >= r.limit {
		return SessionID{}, nil, ErrRegistryFull
	}

	for {
		var id SessionID
		if _, err := rand.Read(id[:]); err != nil {
			return SessionID{}, nil, err
		}
		if _, exists := r.sessions[id]; exists {
			continue
		}
		session := NewSession(peer, backend)
		path, err := session.Attach(peer)
		if err != nil {
			return SessionID{}, nil, err
		}
		r.sessions[id] = &registeredSession{session: session, path: path, released: make(chan struct{})}
		return id, path, nil
	}
}

// Resume requires the verified fingerprint from the new transport.
func (r *Registry) Resume(id SessionID, peer [32]byte) (*Attachment, error) {
	path, _, err := r.resume(id, peer)
	return path, err
}

// ResumeWhenDetached waits for an authenticated session's current path to
// release it. The caller bounds this wait with the negotiation context.
func (r *Registry) ResumeWhenDetached(ctx context.Context, id SessionID, peer [32]byte) (*Attachment, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		path, released, err := r.resume(id, peer)
		if released == nil {
			return path, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-released:
		}
	}
}

func (r *Registry) resume(id SessionID, peer [32]byte) (*Attachment, <-chan struct{}, error) {
	r.mu.Lock()
	entry := r.sessions[id]
	if entry == nil || entry.session.owner != peer {
		r.mu.Unlock()
		return nil, nil, ErrSessionMissing
	}
	if !entry.deadline.IsZero() && !r.now().Before(entry.deadline) {
		delete(r.sessions, id)
		r.mu.Unlock()
		_ = entry.session.Close()
		return nil, nil, ErrSessionMissing
	}

	if entry.path != nil {
		released := entry.released
		r.mu.Unlock()
		return nil, released, ErrSessionBusy
	}
	path, err := entry.session.Attach(peer)
	if err == nil {
		entry.path = path
		entry.released = make(chan struct{})
		entry.deadline = time.Time{}
	}
	r.mu.Unlock()
	return path, nil, err
}

// Detach starts the grace period after all backend I/O on path has stopped.
func (r *Registry) Detach(id SessionID, path *Attachment) {
	r.DetachWithReason(id, path, PathCloseUnknown)
}

// DetachWithReason records the failure observed by the current path.
func (r *Registry) DetachWithReason(id SessionID, path *Attachment, reason PathCloseReason) {
	if reason == "" {
		reason = PathCloseUnknown
	}
	r.detach(id, path, reason)
}

func (r *Registry) detach(id SessionID, path *Attachment, reason PathCloseReason) bool {
	r.mu.Lock()

	entry := r.sessions[id]
	if entry == nil || path == nil || entry.path != path {
		r.mu.Unlock()
		return false
	}
	path.Detach()
	entry.path = nil
	close(entry.released)
	entry.released = nil
	now := r.now()
	entry.deadline = now.Add(r.grace)
	event := r.closedEvent(entry, now, reason)
	r.mu.Unlock()
	r.observeClose(event)
	return true
}

// End removes the session and closes the backend for the current path.
// A stale path cannot close a session that has resumed elsewhere.
func (r *Registry) End(id SessionID, path *Attachment) error {
	return r.EndWithReason(id, path, PathCloseNormal)
}

// EndWithReason records a terminal observation before closing the backend.
func (r *Registry) EndWithReason(id SessionID, path *Attachment, reason PathCloseReason) error {
	if reason == "" {
		reason = PathCloseUnknown
	}
	r.mu.Lock()
	entry := r.sessions[id]
	if entry == nil || path == nil || entry.path != path {
		r.mu.Unlock()
		return ErrSessionMissing
	}
	delete(r.sessions, id)
	close(entry.released)
	event := r.closedEvent(entry, r.now(), reason)
	r.mu.Unlock()
	err := entry.session.Close()
	r.observeClose(event)
	return err
}

// Reap closes expired detached sessions. The serving adapter must call it
// periodically so abandoned sessions are reclaimed without incoming traffic.
func (r *Registry) Reap() int {
	r.mu.Lock()
	now := r.now()
	var expired []*Session
	for id, entry := range r.sessions {
		if !entry.deadline.IsZero() && !now.Before(entry.deadline) {
			delete(r.sessions, id)
			expired = append(expired, entry.session)
		}
	}
	r.mu.Unlock()

	for _, session := range expired {
		_ = session.Close()
	}
	return len(expired)
}
