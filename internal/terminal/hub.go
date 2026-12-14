package terminal

import (
	"context"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/mkaand/allmy-remote/internal/media"
)

type terminalPair struct {
	session media.Session
	agent   *websocket.Conn
	viewer  *websocket.Conn
}

// Hub owns its own isolated session manager. Desktop IDs and role tickets
// cannot authorize this hub, even for the same device and operator. Only
// a future authoritative coordinator may call it, after authenticating
// identities, checking the separate local terminal permission, and
// serializing admission with device revocation and login replacement.
// Nothing constructs this hub in production yet.
type Hub struct {
	mu      sync.Mutex
	manager *media.Manager
	pairs   map[string]*terminalPair
	workers sync.WaitGroup
	closed  bool
}

func NewHub() *Hub {
	return &Hub{manager: media.NewManager(), pairs: make(map[string]*terminalPair)}
}

func (h *Hub) Request(b media.Binding) (media.Session, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return media.Session{}, media.ErrClosed
	}
	// Keep draining pairs in the capacity budget until sockets are released.
	if len(h.pairs) >= media.MaxSessions {
		return media.Session{}, media.ErrCapacity
	}
	for _, p := range h.pairs {
		if p.session.Binding.Device == b.Device {
			return media.Session{}, media.ErrCapacity
		}
	}
	s, err := h.manager.Request(b)
	if err != nil {
		return media.Session{}, err
	}
	p := &terminalPair{session: s}
	h.pairs[s.ID] = p
	h.workers.Add(1)
	go h.run(p)
	return s, nil
}

// Approve is not an authentication boundary. The caller must check the
// current enrolled device, control generation, and terminal opt-in first.
func (h *Hub) Approve(id, device string, generation uint64) (media.Tickets, error) {
	return h.manager.Approve(id, device, generation)
}

// Attach methods take socket ownership only on success. The caller closes
// rejected connections and enforces origin, TLS, compression disabled and
// bounded upgrade admission before invoking them.
func (h *Hub) AttachAgent(id, device string, generation uint64, token string, conn *websocket.Conn) (media.Session, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.pairs[id]
	if h.closed || p == nil || p.agent != nil || conn == nil || conn.Subprotocol() != Protocol {
		return media.Session{}, media.ErrDenied
	}
	s, err := h.manager.AttachAgent(id, device, generation, token)
	if err == nil {
		p.agent = conn
	}
	return s, err
}

func (h *Hub) AttachViewer(id, operator, token string, conn *websocket.Conn) (media.Session, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.pairs[id]
	if h.closed || p == nil || p.viewer != nil || conn == nil || conn.Subprotocol() != Protocol {
		return media.Session{}, media.ErrDenied
	}
	s, err := h.manager.AttachViewer(id, operator, token)
	if err == nil {
		p.viewer = conn
	}
	return s, err
}

func (h *Hub) StopAgent(id, device string, generation uint64) error {
	return h.manager.StopAgent(id, device, generation)
}

func (h *Hub) StopViewer(id, operator string) error {
	return h.manager.StopViewer(id, operator)
}

func (h *Hub) StopDevice(device string) {
	h.manager.StopDevice(device)
}

func (h *Hub) StopConnection(device string, generation uint64) {
	h.manager.StopConnection(device, generation)
}

func (h *Hub) StopOperator(operator string) {
	h.manager.StopOperator(operator)
}

func (h *Hub) run(p *terminalPair) {
	defer h.workers.Done()
	s := p.session
	defer func() {
		_ = h.manager.StopAgent(s.ID, s.Binding.Device, s.Binding.Generation)
		h.mu.Lock()
		agent, viewer := p.agent, p.viewer
		h.mu.Unlock()
		if agent != nil {
			_ = agent.CloseNow()
		}
		if viewer != nil {
			_ = viewer.CloseNow()
		}
		h.mu.Lock()
		delete(h.pairs, s.ID)
		h.mu.Unlock()
	}()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.Done:
			return
		case <-ticker.C:
			h.manager.Sweep()
		case <-s.Ready:
			h.mu.Lock()
			agent, viewer := p.agent, p.viewer
			h.mu.Unlock()
			if agent == nil || viewer == nil {
				return
			}
			ctx, cancel := context.WithCancel(context.Background())
			watch := make(chan struct{})
			go func() {
				defer close(watch)
				select {
				case <-s.Done:
					cancel()
				case <-ctx.Done():
				}
			}()
			select {
			case <-s.Done:
				cancel()
			default:
			}
			runRelay(ctx, agent, viewer)
			cancel()
			<-watch
			return
		}
	}
}

func (h *Hub) Close() {
	h.mu.Lock()
	h.closed = true
	h.manager.Close()
	h.mu.Unlock()
	h.workers.Wait()
}

// BusyDevice includes reserved, attached and draining pairs. The caller
// serializes cross-feature admission under its device registry lock.
func (h *Hub) BusyDevice(device string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, p := range h.pairs {
		if p.session.Binding.Device == device {
			return true
		}
	}
	return false
}
