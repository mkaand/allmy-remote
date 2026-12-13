package terminal

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"testing"
)

func fixture(t *testing.T, direction Direction) (*Stream, *Stream) {
	t.Helper()
	secret := bytes.Repeat([]byte{0x11}, SecretSize)
	id := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x22}, 32))
	s, err := NewStream(secret, id, direction, true)
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewStream(secret, id, direction, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	t.Cleanup(r.Close)
	return s, r
}

func ready(t *testing.T, sender, receiver *Stream) []byte {
	t.Helper()
	packet, err := sender.SealReady()
	if err != nil {
		t.Fatal(err)
	}
	kind, body, err := receiver.Open(packet)
	if err != nil || kind != Ready || body != nil {
		t.Fatal("ready proof rejected or exposed")
	}
	return packet
}

func TestDuplexAndResize(t *testing.T) {
	bs, ar := fixture(t, BrowserToAgent)
	as, br := fixture(t, AgentToBrowser)
	bp, ap := ready(t, bs, ar), ready(t, as, br)
	if bytes.Equal(bp[HeaderSize:], ap[HeaderSize:]) {
		t.Fatal("directional keys not separated")
	}
	resize, err := EncodeResize(120, 40)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []struct {
		s, r *Stream
		kind Kind
		data []byte
	}{
		{bs, ar, Resize, resize[:]},
		{bs, ar, Input, []byte("echo test\r")},
		{as, br, Output, []byte("\x1b[32mtest\x1b[0m\r\n")},
		{as, br, Exit, []byte{0, 0, 0, 0}},
	} {
		packet, err := x.s.Seal(x.kind, x.data)
		if err != nil {
			t.Fatal(err)
		}
		kind, data, err := x.r.Open(packet)
		if err != nil || kind != x.kind || !bytes.Equal(data, x.data) {
			t.Fatal("terminal round trip failed")
		}
		if _, _, err := x.r.Open(packet); err == nil {
			t.Fatal("replay accepted")
		}
	}
	if _, err := as.Seal(Output, []byte("after exit")); err == nil {
		t.Fatal("stream reopened after exit")
	}
}

func TestProtocolRejectsPreReadyAndWrongDirection(t *testing.T) {
	s, r := fixture(t, BrowserToAgent)
	if _, err := s.Seal(Input, []byte("x")); err == nil {
		t.Fatal("input before proof")
	}
	p, err := s.SealReady()
	if err != nil {
		t.Fatal(err)
	}
	_, other := fixture(t, AgentToBrowser)
	if _, _, err := other.Open(p); err == nil {
		t.Fatal("cross-direction proof")
	}
	if _, _, err := r.Open(p); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SealReady(); err == nil {
		t.Fatal("duplicate proof")
	}
	if _, err := s.Seal(Output, []byte("x")); err == nil {
		t.Fatal("invalid direction")
	}
	if _, err := r.Seal(Input, []byte("x")); err == nil {
		t.Fatal("receiver used for sealing")
	}
}

func TestProtocolTamperingAndOrdering(t *testing.T) {
	s, r := fixture(t, BrowserToAgent)
	ready(t, s, r)
	a, err := s.Seal(Input, []byte("abc"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.Seal(Input, []byte("def"))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.Open(b); err == nil {
		t.Fatal("out of order accepted")
	}
	for _, i := range []int{0, 1, 2, 3, 11, 15, HeaderSize, len(a) - 1} {
		bad := bytes.Clone(a)
		bad[i] ^= 1
		if _, _, err := r.Open(bad); err == nil {
			t.Fatalf("tampered offset %d accepted", i)
		}
	}
	secret := bytes.Repeat([]byte{0x12}, SecretSize)
	id := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x22}, 32))
	wrong, err := NewStream(secret, id, BrowserToAgent, false)
	if err != nil {
		t.Fatal(err)
	}
	defer wrong.Close()
	s2, _ := fixture(t, BrowserToAgent)
	p, _ := s2.SealReady()
	if _, _, err := wrong.Open(p); err == nil {
		t.Fatal("wrong secret accepted")
	}
	if _, _, err := r.Open(a); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.Open(b); err != nil {
		t.Fatal(err)
	}
}

func TestProtocolBounds(t *testing.T) {
	s, r := fixture(t, BrowserToAgent)
	ready(t, s, r)
	for _, p := range [][]byte{nil, make([]byte, MaxData+1)} {
		if _, err := s.Seal(Input, p); err == nil {
			t.Fatal("invalid payload size")
		}
	}
	for _, dims := range [][2]uint16{{0, 1}, {1, 0}, {501, 1}, {1, 251}} {
		if _, err := EncodeResize(dims[0], dims[1]); err == nil {
			t.Fatal("invalid dimensions")
		}
	}
	var invalid [4]byte
	binary.BigEndian.PutUint16(invalid[:2], 501)
	binary.BigEndian.PutUint16(invalid[2:], 40)
	if _, err := s.Seal(Resize, invalid[:]); err == nil {
		t.Fatal("invalid resize accepted")
	}
	p, err := s.Seal(Input, make([]byte, MaxData))
	if err != nil || len(p) != MaxPacketSize {
		t.Fatal("maximum input rejected")
	}
	if _, _, err := r.Open(p); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := s.Seal(Input, []byte("x")); err == nil {
		t.Fatal("closed stream")
	}
}

func FuzzParsePacket(f *testing.F) {
	f.Add([]byte{})
	f.Add(make([]byte, HeaderSize+TagSize))
	f.Fuzz(func(t *testing.T, packet []byte) {
		h, err := ParsePacket(packet)
		if err == nil {
			if !h.valid() || len(packet) != HeaderSize+int(h.Length)+TagSize {
				t.Fatal("invalid packet accepted")
			}
		}
	})
}

func TestTerminalModeCryptographicIsolation(t *testing.T) {
	secret := bytes.Repeat([]byte{0x11}, SecretSize)
	id := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{0x22}, 32))
	for _, direction := range []Direction{BrowserToAgent, AgentToBrowser} {
		for _, mode := range []Mode{ModeStandard, ModeElevated} {
			other := ModeStandard
			if mode == ModeStandard {
				other = ModeElevated
			}
			s, err := NewModeStream(secret, id, direction, true, mode)
			if err != nil {
				t.Fatal(err)
			}
			r, err := NewModeStream(secret, id, direction, false, mode)
			if err != nil {
				t.Fatal(err)
			}
			wrong, err := NewModeStream(secret, id, direction, false, other)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(s.Close)
			t.Cleanup(r.Close)
			t.Cleanup(wrong.Close)
			packet, err := s.SealReady()
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := wrong.Open(packet); err == nil {
				t.Fatal("cross-mode Ready accepted")
			}
			if kind, _, err := r.Open(packet); err != nil || kind != Ready {
				t.Fatal("matching mode rejected")
			}
			kind := Input
			if direction == AgentToBrowser {
				kind = Output
			}
			packet, err = s.Seal(kind, []byte("fixture"))
			if err != nil {
				t.Fatal(err)
			}
			if got, data, err := r.Open(packet); err != nil || got != kind || string(data) != "fixture" {
				t.Fatal("mode-specific payload rejected")
			}
		}
	}
	for _, mode := range []Mode{"", "root", "unknown"} {
		if _, err := NewModeStream(secret, id, BrowserToAgent, true, mode); err == nil {
			t.Fatal("invalid explicit cryptographic mode accepted")
		}
	}
}
