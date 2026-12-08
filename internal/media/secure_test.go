package media

import (
	"bytes"
	"strings"
	"testing"
)

func TestSecureMediaAuthentication(t *testing.T) {
	secret := bytes.Repeat([]byte{7}, SecretSize)
	id := strings.Repeat("A", 43)
	sender, err := NewSecureSession(secret, id)
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	viewer, err := NewSecureSession(secret, id)
	if err != nil {
		t.Fatal(err)
	}
	defer viewer.Close()
	proof := viewer.ViewerProof()
	if !sender.VerifyViewer(proof[:]) {
		t.Fatal("proof mismatch")
	}
	proof[0] ^= 1
	if sender.VerifyViewer(proof[:]) {
		t.Fatal("forged proof")
	}
	h := Header{Sequence: 1, Width: 32, Height: 16, Length: 4}
	plain := []byte("JPEG")
	packet, err := sender.Seal(nil, h, plain)
	if err != nil || bytes.Contains(packet[HeaderSize:], plain) {
		t.Fatal("seal failed")
	}
	if _, err := sender.Seal(nil, h, plain); err == nil {
		t.Fatal("nonce reuse")
	}
	for _, offset := range []int{2, 11, 13, 19, HeaderSize, len(packet) - 1} {
		tampered := bytes.Clone(packet)
		tampered[offset] ^= 1
		if _, _, err := viewer.Open(nil, tampered); err == nil {
			t.Fatal("tampering accepted", offset)
		}
	}
	wrong, err := NewSecureSession(secret, strings.Repeat("B", 42)+"A")
	if err != nil {
		t.Fatal(err)
	}
	defer wrong.Close()
	if _, _, err := wrong.Open(nil, packet); err == nil {
		t.Fatal("cross-session frame accepted")
	}
	wrongProof := wrong.ViewerProof()
	if sender.VerifyViewer(wrongProof[:]) {
		t.Fatal("cross-session proof accepted")
	}
	got, decoded, err := viewer.Open(nil, packet)
	if err != nil || got != h || !bytes.Equal(decoded, plain) {
		t.Fatal("open failed", err)
	}
	if _, _, err := viewer.Open(nil, packet); err == nil {
		t.Fatal("replay accepted")
	}
	viewer.Close()
	if _, _, err := viewer.Open(nil, packet); err == nil {
		t.Fatal("closed key accepted")
	}
}

func TestSecureMediaBounds(t *testing.T) {
	secret, err := NewMediaSecret()
	if err != nil || len(MediaCode(secret)) != 22 {
		t.Fatal("secret generation")
	}
	s, err := NewSecureSession(secret[:], strings.Repeat("A", 43))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	data := make([]byte, MaxPayload)
	h := Header{Sequence: 1, Width: MaxWidth, Height: MaxHeight, Length: MaxPayload}
	packet, err := s.Seal(nil, h, data)
	if err != nil || len(packet) != SecureMaxMessageSize {
		t.Fatal("maximum packet")
	}
	for _, invalid := range [][]byte{packet[:len(packet)-1], append(bytes.Clone(packet), 0), packet[:HeaderSize]} {
		if _, _, err := ParseSecureFrame(invalid); err == nil {
			t.Fatal("invalid length")
		}
	}
}
