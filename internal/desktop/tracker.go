package desktop

import (
	"context"
	"log"
	"sync"
	"time"

	"github.com/despachovault/vlatop/internal/incus"
	"github.com/despachovault/vlatop/internal/store"
)

// IdleTracker monitors user activity and gracefully stops containers after idleTimeout.
type IdleTracker struct {
	mu          sync.Mutex
	lastSeen    map[int64]time.Time
	activeWS    map[int64]int
	store       *store.Store
	backend     incus.Backend
	idleTimeout time.Duration
	debianFn    func() string
	guiSweepFn  func(context.Context)
}

// NewIdleTracker creates a new tracker with the configured inactivity timeout (e.g. 1h).
func NewIdleTracker(st *store.Store, backend incus.Backend, idleTimeout time.Duration, debianFn func() string) *IdleTracker {
	return &IdleTracker{
		lastSeen:    make(map[int64]time.Time),
		activeWS:    make(map[int64]int),
		store:       st,
		backend:     backend,
		idleTimeout: idleTimeout,
		debianFn:    debianFn,
	}
}

// Touch records user activity in memory and asynchronously persists last_seen_at.
func (t *IdleTracker) Touch(userID int64) {
	now := time.Now()
	t.mu.Lock()
	t.lastSeen[userID] = now
	t.mu.Unlock()
	go func() {
		_ = t.store.TouchUserLastSeen(userID, now.Unix())
	}()
}

// AddWS increments the live WebSocket count for a user.
func (t *IdleTracker) AddWS(userID int64) {
	t.mu.Lock()
	t.activeWS[userID]++
	t.lastSeen[userID] = time.Now()
	t.mu.Unlock()
}

// RemoveWS decrements the live WebSocket count for a user.
func (t *IdleTracker) RemoveWS(userID int64) {
	t.mu.Lock()
	if t.activeWS[userID] > 0 {
		t.activeWS[userID]--
	}
	t.lastSeen[userID] = time.Now()
	t.mu.Unlock()
}

// ActiveConnections returns how many live WS sessions a user currently has.
func (t *IdleTracker) ActiveConnections(userID int64) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.activeWS[userID]
}

// LastSeen returns the last tracked activity timestamp for a user.
func (t *IdleTracker) LastSeen(userID int64) time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lastSeen[userID]
}

// SetTimeout updates the idle shutdown timeout dynamically (e.g. from /admin).
func (t *IdleTracker) SetTimeout(d time.Duration) {
	if d <= 0 {
		return
	}
	t.mu.Lock()
	t.idleTimeout = d
	t.mu.Unlock()
}

// GetTimeout returns the current idle timeout.
func (t *IdleTracker) GetTimeout() time.Duration {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.idleTimeout
}

// Run starts the background idle-shutdown sweep until ctx is canceled.
func (t *IdleTracker) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			t.Sweep(ctx)
		}
	}
}

// SetGUISweep registers an optional callback to stop idle Xpra GUI sessions independently of container shutdown.
func (t *IdleTracker) SetGUISweep(fn func(context.Context)) {
	t.mu.Lock()
	t.guiSweepFn = fn
	t.mu.Unlock()
}

// Sweep gracefully stops any running container that has been idle longer than idleTimeout.
func (t *IdleTracker) Sweep(ctx context.Context) {
	t.mu.Lock()
	guiSweep := t.guiSweepFn
	t.mu.Unlock()
	if guiSweep != nil {
		guiSweep(ctx)
	}
	_ = t.store.PurgeExpiredSessions()
	users, err := t.store.ListUsers()
	if err != nil {
		return
	}
	timeout := t.GetTimeout()
	now := time.Now()
	for _, u := range users {
		t.mu.Lock()
		ws := t.activeWS[u.ID]
		last := t.lastSeen[u.ID]
		t.mu.Unlock()

		if ws > 0 {
			continue
		}
		if last.IsZero() && u.LastSeenAt > 0 {
			last = time.Unix(u.LastSeenAt, 0)
		}
		if last.IsZero() || now.Sub(last) < timeout {
			continue
		}
		spec := incus.ContainerSpec{
			Name:          u.ContainerName,
			Username:      u.Username,
			DebianRelease: t.debianFn(),
			DiskGB:        u.DiskGB,
			MemoryMB:      u.MemoryMB,
			CPUs:          u.CPUs,
		}
		st, err := t.backend.Status(ctx, spec)
		if err != nil || !st.Running {
			continue
		}
		log.Printf("[idle] shutting down container %s (idle >= %s)", u.ContainerName, timeout)
		if err := t.backend.Stop(ctx, u.ContainerName); err != nil {
			log.Printf("[idle] error stopping %s: %v", u.ContainerName, err)
		}
	}
}
