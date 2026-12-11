package agent

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/mkaand/allmy-remote/internal/capture"
	"github.com/mkaand/allmy-remote/internal/media"
)

// MediaGrant is a short-lived, single-use attachment issued by the trusted
// coordinator after local approval. It is never persisted or logged.
type MediaGrant struct {
	Session string
	Ticket  string
}

// CaptureSource borrows native BGRA frames synchronously. The source must
// return on context cancellation; native driver calls may delay that return.
type CaptureSource func(context.Context, func(capture.Frame) error) error

// RunMediaSender is a single authorized view-only session, not a reconnect
// loop. The caller must bind ctx to current control presence and explicit
// local consent, and keep a visible Stop indicator until this function returns.
// No current production control path invokes this function.
func RunMediaSender(ctx context.Context, state State, grant MediaGrant, base *http.Client, allowed func() bool, source CaptureSource) error {
	return runMediaSender(ctx, state, grant, base, allowed, source, nil) // legacy loopback fixture only
}

func RunSecureMediaSender(ctx context.Context, state State, grant MediaGrant, base *http.Client, allowed func() bool, source CaptureSource, secret []byte) error {
	secure, err := media.NewSecureSession(secret, grant.Session)
	if err != nil {
		return err
	}
	defer secure.Close()
	return runMediaSender(ctx, state, grant, base, allowed, source, secure)
}

func runMediaSender(ctx context.Context, state State, grant MediaGrant, base *http.Client, allowed func() bool, source CaptureSource, secure *media.SecureSession) error {
	if !state.Valid() || (secure == nil && !media.IsolatedOrigin(state.Origin)) || !token(grant.Session, 32) || !token(grant.Ticket, 32) || base == nil || allowed == nil || source == nil || ctx.Err() != nil || !allowed() {
		return errors.New("media session unavailable")
	}
	ref := media.DiagnosticRef(grant.Session)
	protocol := media.Protocol
	startSize := media.StartSize
	if secure != nil {
		protocol, startSize = media.SecureProtocol, media.ProofSize
	}
	headers := http.Header{
		"Authorization":         {"Bearer " + state.Credential},
		"X-AllMy-Media-Session": {grant.Session},
		"X-AllMy-Media-Ticket":  {grant.Ticket},
	}
	dialCtx, stop := context.WithTimeout(ctx, 5*time.Second)
	conn, _, err := websocket.Dial(dialCtx, "wss"+strings.TrimPrefix(state.Origin, "https")+"/api/v1/media/agent", &websocket.DialOptions{
		HTTPClient:      client(base),
		HTTPHeader:      headers,
		Subprotocols:    []string{protocol},
		CompressionMode: websocket.CompressionDisabled,
	})
	stop()
	if err != nil {
		return errors.New("media attachment failed")
	}
	defer conn.CloseNow()
	if conn.Subprotocol() != protocol {
		return errors.New("media protocol unavailable")
	}
	conn.SetReadLimit(int64(startSize))
	startCtx, stop := context.WithTimeout(ctx, media.AttachmentTTL)
	kind, data, err := conn.Read(startCtx)
	stop()
	start := media.StartMessage()
	validStart := bytes.Equal(data, start[:])
	if secure != nil {
		validStart = secure.VerifyViewer(data)
	}
	clear(data)
	if err != nil || kind != websocket.MessageBinary || !validStart || ctx.Err() != nil || !allowed() {
		return errors.New("media activation denied")
	}

	sessionCtx, cancel := context.WithCancel(ctx)
	var workers sync.WaitGroup
	workers.Add(2)
	go func() {
		defer workers.Done()
		defer cancel()
		// Service control frames; any further application message is invalid.
		_, data, readErr := conn.Read(sessionCtx)
		clear(data)
		reason := media.DiagnosticError(readErr)
		if readErr == nil {
			reason = "unexpected_message"
		}
		log.Printf("media ref=%s stage=agent_socket_read_end reason=%s", ref, reason)
	}()
	go func() {
		defer workers.Done()
		defer cancel()
		ticker := time.NewTicker(media.PingInterval)
		defer ticker.Stop()
		for {
			select {
			case <-sessionCtx.Done():
				return
			case <-ticker.C:
				pingCtx, stop := context.WithTimeout(sessionCtx, media.PongTimeout)
				err := conn.Ping(pingCtx)
				stop()
				if err != nil {
					log.Printf("media ref=%s stage=agent_ping_end reason=%s", ref, media.DiagnosticError(err))
					return
				}
			}
		}
	}()
	defer func() {
		cancel()
		_ = conn.CloseNow()
		workers.Wait()
	}()

	var encoder capture.Encoder
	size := media.MaxMessageSize
	if secure != nil {
		size = media.SecureMaxMessageSize
	}
	buffer := make([]byte, size)
	defer clear(buffer)
	var seq uint64
	var last time.Time
	var previous [32]byte
	defer clear(previous[:])
	check := func() error {
		if err := sessionCtx.Err(); err != nil {
			return err
		}
		if !allowed() {
			return errors.New("local capture permission ended")
		}
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	log.Printf("media ref=%s stage=agent_capture_start", ref)
	callbackFailure := false
	err = source(sessionCtx, func(frame capture.Frame) (frameErr error) {
		defer func() {
			if frameErr != nil {
				callbackFailure = true
				log.Printf("media ref=%s stage=agent_frame_callback_end reason=%s", ref, media.DiagnosticError(frameErr))
			}
		}()
		if err := check(); err != nil {
			return err
		}
		now := time.Now()
		if !last.IsZero() && now.Sub(last) < time.Second/media.MaxFPS {
			return nil // Drop rather than build a queue.
		}
		last = now
		fingerprint, err := frame.Fingerprint()
		if err != nil {
			return err
		}
		if seq != 0 && fingerprint == previous {
			return nil // Identical pixels and geometry; no encoding or send.
		}
		err = encoder.Encode(frame, func(out capture.EncodedFrame) error {
			if err := check(); err != nil {
				return err
			}
			if seq == ^uint64(0) {
				return media.ErrFrame
			}
			seq++
			h := media.Header{Sequence: seq, Width: uint16(out.Width), Height: uint16(out.Height), Length: uint32(len(out.JPEG))}
			var message []byte
			if secure != nil {
				var err error
				message, err = secure.Seal(buffer[:0], h, out.JPEG)
				if err != nil {
					return err
				}
			} else {
				header, err := media.MarshalHeader(h)
				if err != nil {
					return err
				}
				copy(buffer, header[:])
				copy(buffer[media.HeaderSize:], out.JPEG)
				message = buffer[:media.HeaderSize+len(out.JPEG)]
			}
			if err := check(); err != nil {
				clear(message)
				return err
			}
			defer clear(message)
			writeCtx, stop := context.WithTimeout(sessionCtx, media.WriteTimeout)
			defer stop()
			err := conn.Write(writeCtx, websocket.MessageBinary, message)
			if err != nil {
				log.Printf("media ref=%s stage=agent_media_write_end reason=%s", ref, media.DiagnosticError(err))
			}
			return err
		})
		if err == nil {
			previous = fingerprint
		}
		return err
	})
	log.Printf("media ref=%s stage=agent_capture_end reason=%s callback_failure=%t media_context=%s control_context=%s",
		ref, media.DiagnosticError(err), callbackFailure, media.DiagnosticError(sessionCtx.Err()), media.DiagnosticError(ctx.Err()))
	return err
}
