package media

import (
	"bytes"
	"testing"
)

func TestFrameContract(t *testing.T) {
	h := Header{Sequence: 1, Width: 1280, Height: 720, Length: 3}
	b, err := MarshalHeader(h)
	want := []byte{'A', 'M', 1, 0, 0, 0, 0, 0, 0, 0, 0, 1, 5, 0, 2, 208, 0, 0, 0, 3}
	if err != nil || !bytes.Equal(b[:], want) {
		t.Fatal("unexpected wire header")
	}
	msg := append(b[:], 1, 2, 3)
	got, payload, err := ParseFrame(msg)
	if err != nil || got != h || !bytes.Equal(payload, []byte{1, 2, 3}) {
		t.Fatal("round trip failed")
	}
	payload[0] = 9
	if msg[HeaderSize] != 9 {
		t.Fatal("payload must be borrowed")
	}
	for _, i := range []int{0, 1, 2, 3} {
		bad := append([]byte(nil), msg...)
		bad[i] ^= 0xff
		if _, _, err := ParseFrame(bad); err == nil {
			t.Fatal("invalid header accepted")
		}
	}
	for _, bad := range [][]byte{nil, msg[:19], msg[:len(msg)-1], append(msg, 0), make([]byte, MaxMessageSize+1)} {
		if _, _, err := ParseFrame(bad); err == nil {
			t.Fatal("invalid message length accepted")
		}
	}
}

func TestFrameBounds(t *testing.T) {
	for _, h := range []Header{
		{0, 1, 1, 1},
		{1, 0, 1, 1},
		{1, 1, 0, 1},
		{1, MaxWidth + 1, 1, 1},
		{1, 1, MaxHeight + 1, 1},
		{1, 1, 1, 0},
		{1, 1, 1, MaxPayload + 1},
	} {
		if _, err := MarshalHeader(h); err == nil {
			t.Fatal("invalid metadata accepted")
		}
	}
	h := Header{1, MaxWidth, MaxHeight, MaxPayload}
	b, err := MarshalHeader(h)
	if err != nil {
		t.Fatal(err)
	}
	msg := make([]byte, MaxMessageSize)
	copy(msg, b[:])
	if got, p, err := ParseFrame(msg); err != nil || got != h || len(p) != MaxPayload {
		t.Fatal("exact upper bound rejected")
	}
	for _, offset := range []int{4, 12, 14, 16} {
		bad := b
		for i := offset; i < HeaderSize; i++ {
			bad[i] = 0
		}
		if _, err := ParseHeader(bad[:]); err == nil {
			t.Fatal("zero metadata accepted")
		}
	}
}

func TestSequence(t *testing.T) {
	var s Sequence
	if s.Accept(0) || !s.Accept(1) || s.Accept(1) || !s.Accept(3) || s.Accept(2) ||
		!s.Accept(^uint64(0)) || s.Accept(1) || s.Accept(0) {
		t.Fatal("sequence invariant violated")
	}
}

func FuzzParseFrame(f *testing.F) {
	b, _ := MarshalHeader(Header{1, 1, 1, 1})
	f.Add(append(b[:], 0))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		h, p, err := ParseFrame(data)
		if err != nil {
			return
		}
		b, err := MarshalHeader(h)
		if err != nil || len(p) != int(h.Length) || !bytes.Equal(b[:], data[:HeaderSize]) {
			t.Fatal("accepted invalid frame")
		}
	})
}
