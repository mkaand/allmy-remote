package media

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func testManager(t *testing.T) (*Manager, *time.Time) {
	t.Helper()
	m := NewManager()
	now := time.Unix(100, 0)
	m.now = func() time.Time { return now }
	t.Cleanup(m.Close)
	return m, &now
}

func signalClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func request(t *testing.T, m *Manager, b Binding) Session {
	t.Helper()
	s, err := m.Request(b)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func approve(t *testing.T, m *Manager, s Session) Tickets {
	t.Helper()
	tickets, err := m.Approve(s.ID, s.Binding.Device, s.Binding.Generation)
	if err != nil {
		t.Fatal(err)
	}
	return tickets
}

func TestSessionLifecycle(t *testing.T) {
	m, _ := testManager(t)
	b := Binding{"login", "device", 1}
	s := request(t, m, b)
	if s.State != Requested || signalClosed(s.Ready) || signalClosed(s.Done) {
		t.Fatal("invalid initial state")
	}
	if _, err := m.Request(b); !errors.Is(err, ErrCapacity) {
		t.Fatal("duplicate device request accepted")
	}
	if _, err := m.AttachAgent(s.ID, b.Device, b.Generation, ""); !errors.Is(err, ErrDenied) {
		t.Fatal("attach before consent accepted")
	}
	if _, err := m.Approve(s.ID, b.Device, 2); !errors.Is(err, ErrDenied) {
		t.Fatal("wrong generation approved")
	}
	if _, err := m.Approve(s.ID, "other", 1); !errors.Is(err, ErrDenied) {
		t.Fatal("wrong device approved")
	}
	tickets := approve(t, m, s)
	if tickets.Agent == tickets.Viewer || len(tickets.Agent) != 43 || len(tickets.Viewer) != 43 {
		t.Fatal("invalid ticket generation")
	}
	if _, err := m.Approve(s.ID, b.Device, 1); !errors.Is(err, ErrDenied) {
		t.Fatal("duplicate approval accepted")
	}
	if _, err := m.AttachAgent(s.ID, "other", 1, tickets.Agent); !errors.Is(err, ErrDenied) {
		t.Fatal("cross-device ticket accepted")
	}
	if _, err := m.AttachAgent(s.ID, b.Device, 2, tickets.Agent); !errors.Is(err, ErrDenied) {
		t.Fatal("cross-generation ticket accepted")
	}
	if _, err := m.AttachAgent(s.ID, b.Device, 1, tickets.Viewer); !errors.Is(err, ErrDenied) {
		t.Fatal("cross-role ticket accepted")
	}
	if _, err := m.AttachViewer(s.ID, "other", tickets.Viewer); !errors.Is(err, ErrDenied) {
		t.Fatal("cross-operator ticket accepted")
	}
	if _, err := m.AttachViewer(s.ID, b.Operator, tickets.Agent); !errors.Is(err, ErrDenied) {
		t.Fatal("agent ticket accepted as viewer")
	}
	first, err := m.AttachViewer(s.ID, b.Operator, tickets.Viewer)
	if err != nil || first.State != Attaching || signalClosed(s.Ready) {
		t.Fatal("activated before both attachments")
	}
	if _, err := m.AttachViewer(s.ID, b.Operator, tickets.Viewer); !errors.Is(err, ErrDenied) {
		t.Fatal("viewer replay accepted")
	}
	active, err := m.AttachAgent(s.ID, b.Device, 1, tickets.Agent)
	if err != nil || active.State != Active || !active.Deadline.IsZero() || !signalClosed(s.Ready) || signalClosed(s.Done) {
		t.Fatal("failed to activate")
	}
	if _, err := m.AttachAgent(s.ID, b.Device, 1, tickets.Agent); !errors.Is(err, ErrDenied) {
		t.Fatal("agent replay accepted")
	}
	if err := m.StopViewer(s.ID, "other"); !errors.Is(err, ErrDenied) {
		t.Fatal("wrong operator stopped session")
	}
	if err := m.StopAgent(s.ID, b.Device, 2); !errors.Is(err, ErrDenied) {
		t.Fatal("wrong generation stopped session")
	}
	m.StopConnection(b.Device, 2)
	if signalClosed(s.Done) {
		t.Fatal("unrelated connection stopped session")
	}
	if err := m.StopAgent(s.ID, b.Device, 1); err != nil || !signalClosed(s.Done) {
		t.Fatal("local stop failed")
	}
	if err := m.StopAgent(s.ID, b.Device, 1); err != nil {
		t.Fatal("stop not idempotent")
	}
	replacement := request(t, m, b)
	if replacement.ID == s.ID || signalClosed(replacement.Ready) {
		t.Fatal("old session restored")
	}
	if _, err := m.AttachAgent(replacement.ID, b.Device, 1, tickets.Agent); !errors.Is(err, ErrDenied) {
		t.Fatal("old token accepted")
	}
}

func TestExpiration(t *testing.T) {
	m, now := testManager(t)
	b := Binding{"login", "device", 1}
	s := request(t, m, b)
	*now = now.Add(ConsentTTL)
	if _, err := m.Approve(s.ID, b.Device, 1); !errors.Is(err, ErrDenied) || !signalClosed(s.Done) {
		t.Fatal("expired consent accepted")
	}
	s = request(t, m, b)
	tickets := approve(t, m, s)
	if _, err := m.AttachAgent(s.ID, b.Device, 1, tickets.Agent); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(AttachmentTTL)
	m.Sweep()
	if !signalClosed(s.Done) || signalClosed(s.Ready) {
		t.Fatal("half attached session not expired")
	}
	if _, err := m.AttachViewer(s.ID, b.Operator, tickets.Viewer); !errors.Is(err, ErrDenied) {
		t.Fatal("expired attachment accepted")
	}
}

func TestCapacityAndRevocation(t *testing.T) {
	m, _ := testManager(t)
	if _, err := m.Request(Binding{}); !errors.Is(err, ErrDenied) {
		t.Fatal("empty binding accepted")
	}
	var sessions []Session
	for i := 0; i < MaxSessions; i++ {
		sessions = append(sessions, request(t, m, Binding{"login", fmt.Sprint(i), 1}))
	}
	if _, err := m.Request(Binding{"other", "extra", 1}); !errors.Is(err, ErrCapacity) {
		t.Fatal("capacity exceeded")
	}
	m.StopDevice("0")
	if !signalClosed(sessions[0].Done) || signalClosed(sessions[1].Done) {
		t.Fatal("revocation not scoped")
	}
	extra := request(t, m, Binding{"other", "extra", 1})
	m.StopOperator("login")
	for _, s := range sessions {
		if !signalClosed(s.Done) {
			t.Fatal("logout failed")
		}
	}
	if signalClosed(extra.Done) {
		t.Fatal("unrelated login stopped")
	}
	m.Close()
	m.Close()
	if !signalClosed(extra.Done) {
		t.Fatal("shutdown failed")
	}
	if _, err := m.Request(Binding{"other", "extra", 1}); !errors.Is(err, ErrClosed) {
		t.Fatal("closed manager accepted request")
	}
}

func TestStopRacesApprovalAndAttach(t *testing.T) {
	m, _ := testManager(t)
	b := Binding{"login", "device", 1}
	for i := 0; i < 100; i++ {
		s := request(t, m, b)
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			tickets, err := m.Approve(s.ID, b.Device, 1)
			if err == nil {
				_, _ = m.AttachAgent(s.ID, b.Device, 1, tickets.Agent)
				_, _ = m.AttachViewer(s.ID, b.Operator, tickets.Viewer)
			}
		}()
		go func() {
			defer wg.Done()
			m.StopConnection(b.Device, 1)
		}()
		wg.Wait()
		if !signalClosed(s.Done) {
			t.Fatal("stop did not win")
		}
		if _, err := m.Approve(s.ID, b.Device, 1); !errors.Is(err, ErrDenied) {
			t.Fatal("terminal session resurrected")
		}
	}
}
