package media

import (
	"context"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const Protocol = "allmy.media.v1"

type pair struct {
	session Session
	agent   *websocket.Conn
	viewer  *websocket.Conn
}

// Hub owns an isolated media manager and the accepted sockets handed to it.
// It is not an HTTP handler. Only an authoritative coordinator may call it:
// authenticate both roles and serialize admission with logout, revocation
// and connection replacement. Never derive a Binding from client JSON.
// No production server constructs a Hub in this increment.
type Hub struct {
	mu      sync.Mutex
	manager *Manager
	pairs   map[string]*pair
	workers sync.WaitGroup
	closed  bool
}

func NewHub() *Hub {
	return &Hub{manager: NewManager(), pairs: make(map[string]*pair)}
}

func (h *Hub) Request(b Binding) (Session, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return Session{}, ErrClosed
	}
	// Count draining pairs as well as live sessions; cancellation is not
	// evidence that the old socket workers or buffers have been released.
	if len(h.pairs) >= MaxSessions {
		return Session{}, ErrCapacity
	}
	for _, p := range h.pairs {
		if p.session.Binding.Device == b.Device {
			return Session{}, ErrCapacity
		}
	}
	s, err := h.manager.Request(b)
	if err != nil {
		return Session{}, err
	}
	p := &pair{session: s}
	h.pairs[s.ID] = p
	h.workers.Add(1)
	go h.run(p)
	return s, nil
}

func (h *Hub) Approve(id, device string, generation uint64) (Tickets, error) {
	return h.manager.Approve(id, device, generation)
}

// AttachAgent and AttachViewer take ownership only on success. The caller
// closes a rejected socket. The HTTP upgrade must already be authenticated,
// origin checked (viewer), compression disabled and admission bounded.
// A successful attachment does not permit capture until Ready and current
// local consent have been checked; Done must always terminate the sender.
func (h *Hub) AttachAgent(id, device string, generation uint64, token string, conn *websocket.Conn) (Session, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.pairs[id]
	if h.closed || p == nil || p.agent != nil || conn == nil || conn.Subprotocol() != Protocol {
		return Session{}, ErrDenied
	}
	s, err := h.manager.AttachAgent(id, device, generation, token)
	if err == nil {
		p.agent = conn
	}
	return s, err
}

func (h *Hub) AttachViewer(id, operator, token string, conn *websocket.Conn) (Session, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p := h.pairs[id]
	if h.closed || p == nil || p.viewer != nil || conn == nil || conn.Subprotocol() != Protocol {
		return Session{}, ErrDenied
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

func (h *Hub) run(p *pair) {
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
			// An agent must not capture until the authenticated relay confirms
			// both role attachments. Stop can cancel this bounded write.
			start := StartMessage()
			writeCtx, stop := context.WithTimeout(ctx, WriteTimeout)
			err := agent.Write(writeCtx, websocket.MessageBinary, start[:])
			stop()
			if err == nil && ctx.Err() == nil {
				runPair(ctx, agent, viewer)
			}
			cancel()
			<-watch
			return
		}
	}
}

// Close permanently prevents new admissions, cancels all pairs and waits
// until socket workers and owned frame buffers have been released.
func (h *Hub) Close() {
	h.mu.Lock()
	h.closed = true
	h.manager.Close()
	h.mu.Unlock()
	h.workers.Wait()
}
