package media

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"sync"
	"time"
)

const (
	ConsentTTL    = 60 * time.Second
	AttachmentTTL = 15 * time.Second
	MaxSessions   = 4
	MaxIdentity   = 128
)

var (
	ErrDenied   = errors.New("media authorization denied")
	ErrCapacity = errors.New("media session capacity reached")
	ErrClosed   = errors.New("media manager closed")
)

// Binding contains trusted, server-derived identities, not credentials or
// client-asserted IDs. Operator is an opaque login instance identifier, Device
// is the enrolled device ID, Generation is its current control connection.
// The caller must authenticate and revalidate both peers at every boundary.
type Binding struct {
	Operator   string
	Device     string
	Generation uint64
}

func (b Binding) valid() bool {
	return len(b.Operator) > 0 && len(b.Operator) <= MaxIdentity &&
		len(b.Device) > 0 && len(b.Device) <= MaxIdentity && b.Generation != 0
}

type State uint8

const (
	Requested State = iota + 1
	Attaching
	Active
)

// Session is a snapshot, never an authorization credential. Ready closes when
// both attachments succeed. Done closes on any terminal transition. A consumer
// must observe Done even if Ready has already closed; neither is a substitute
// for authorization. Deadline is zero in Active state.
type Session struct {
	ID       string
	Binding  Binding
	State    State
	Deadline time.Time
	Ready    <-chan struct{}
	Done     <-chan struct{}
}

// Tickets are returned once after approval. Never log, persist, or place in
// URLs. The integration must deliver each only to its authenticated peer.
type Tickets struct {
	Agent  string
	Viewer string
}

type entry struct {
	session        Session
	ready          chan struct{}
	done           chan struct{}
	agentHash      [32]byte
	viewerHash     [32]byte
	agentAttached  bool
	viewerAttached bool
}

// Manager serializes transitions and bounds all pending and active entries.
// Terminal entries are removed, and their Done signal is closed exactly once.
// No background goroutine is created. The future transport must call Sweep
// periodically and wire authoritative logout, revoke and connection-loss
// events to the stop methods before exposing a route.
type Manager struct {
	mu      sync.Mutex
	entries map[string]*entry
	closed  bool
	now     func() time.Time
}

func NewManager() *Manager {
	return &Manager{entries: make(map[string]*entry), now: time.Now}
}

func randomToken() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

func matches(token string, want [32]byte) bool {
	if len(token) != 43 {
		return false
	}
	got := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(got[:], want[:]) == 1
}

// Request reserves a single view-only primary-display session. No capture
// may start until local approval and both role-bound attachments succeed.
func (m *Manager) Request(b Binding) (Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.sweep(now)
	if m.closed {
		return Session{}, ErrClosed
	}
	if !b.valid() {
		return Session{}, ErrDenied
	}
	if len(m.entries) >= MaxSessions {
		return Session{}, ErrCapacity
	}
	for _, e := range m.entries {
		if e.session.Binding.Device == b.Device {
			return Session{}, ErrCapacity
		}
	}
	id, err := randomToken()
	if err != nil {
		return Session{}, err
	}
	if _, exists := m.entries[id]; exists {
		return Session{}, ErrDenied
	}
	ready, done := make(chan struct{}), make(chan struct{})
	s := Session{ID: id, Binding: b, State: Requested, Deadline: now.Add(ConsentTTL), Ready: ready, Done: done}
	m.entries[id] = &entry{session: s, ready: ready, done: done}
	return s, nil
}

// Approve is called only after explicit local consent from the authenticated
// device's current control connection. Approval and entry into Attaching are
// atomic; there is no intermediate state in which capture is permitted.
func (m *Manager) Approve(id, device string, generation uint64) (Tickets, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	m.sweep(now)
	e := m.entries[id]
	if e == nil || e.session.State != Requested || !deviceMatches(e, device, generation) {
		return Tickets{}, ErrDenied
	}
	agent, err := randomToken()
	if err != nil {
		m.end(id, e)
		return Tickets{}, err
	}
	viewer, err := randomToken()
	if err != nil || agent == viewer {
		m.end(id, e)
		if err != nil {
			return Tickets{}, err
		}
		return Tickets{}, ErrDenied
	}
	e.agentHash = sha256.Sum256([]byte(agent))
	e.viewerHash = sha256.Sum256([]byte(viewer))
	e.session.State = Attaching
	e.session.Deadline = now.Add(AttachmentTTL)
	return Tickets{Agent: agent, Viewer: viewer}, nil
}

func deviceMatches(e *entry, device string, generation uint64) bool {
	return e.session.Binding.Device == device && e.session.Binding.Generation == generation
}

// AttachAgent consumes the agent ticket once for the bound device generation.
func (m *Manager) AttachAgent(id, device string, generation uint64, token string) (Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweep(m.now())
	e := m.entries[id]
	if e == nil || e.session.State != Attaching || !deviceMatches(e, device, generation) ||
		e.agentAttached || !matches(token, e.agentHash) {
		return Session{}, ErrDenied
	}
	e.agentAttached = true
	e.agentHash = [32]byte{}
	return activate(e), nil
}

// AttachViewer consumes the viewer ticket once for the bound operator login.
func (m *Manager) AttachViewer(id, operator, token string) (Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweep(m.now())
	e := m.entries[id]
	if e == nil || e.session.State != Attaching || e.session.Binding.Operator != operator ||
		e.viewerAttached || !matches(token, e.viewerHash) {
		return Session{}, ErrDenied
	}
	e.viewerAttached = true
	e.viewerHash = [32]byte{}
	return activate(e), nil
}

func activate(e *entry) Session {
	if e.agentAttached && e.viewerAttached {
		e.session.State = Active
		e.session.Deadline = time.Time{}
		close(e.ready)
	}
	return e.session
}

// StopAgent also covers denial before approval. A missing entry is already
// terminal; a mismatched live entry is denied.
func (m *Manager) StopAgent(id, device string, generation uint64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweep(m.now())
	e := m.entries[id]
	if e == nil {
		return nil
	}
	if !deviceMatches(e, device, generation) {
		return ErrDenied
	}
	m.end(id, e)
	return nil
}

func (m *Manager) StopViewer(id, operator string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweep(m.now())
	e := m.entries[id]
	if e == nil {
		return nil
	}
	if e.session.Binding.Operator != operator {
		return ErrDenied
	}
	m.end(id, e)
	return nil
}

// StopDevice is a trusted registry event (revocation), not a client action.
func (m *Manager) StopDevice(device string) {
	m.stopMatching(func(b Binding) bool { return b.Device == device })
}

// StopConnection ends only the lost control connection generation.
func (m *Manager) StopConnection(device string, generation uint64) {
	m.stopMatching(func(b Binding) bool { return b.Device == device && b.Generation == generation })
}

// StopOperator covers logout, replacement login and operator session expiry.
func (m *Manager) StopOperator(operator string) {
	m.stopMatching(func(b Binding) bool { return b.Operator == operator })
}

func (m *Manager) stopMatching(match func(Binding) bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweep(m.now())
	for id, e := range m.entries {
		if match(e.session.Binding) {
			m.end(id, e)
		}
	}
}

func (m *Manager) Sweep() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sweep(m.now())
}

func (m *Manager) sweep(now time.Time) {
	for id, e := range m.entries {
		if !e.session.Deadline.IsZero() && !now.Before(e.session.Deadline) {
			m.end(id, e)
		}
	}
}

func (m *Manager) end(id string, e *entry) {
	e.agentHash = [32]byte{}
	e.viewerHash = [32]byte{}
	delete(m.entries, id)
	close(e.done)
}

// Close is permanent and idempotent. New requests cannot resurrect sessions.
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	for id, e := range m.entries {
		m.end(id, e)
	}
}
