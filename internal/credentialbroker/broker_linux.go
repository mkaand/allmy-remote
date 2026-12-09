//go:build linux

// Package credentialbroker defines a bounded, local-only protocol for an
// explicitly provisioned credential vault. It does not install services.
package credentialbroker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"github.com/mkaand/allmy-remote/internal/agent"
	"github.com/mkaand/allmy-remote/internal/credentialvault"
)

const (
	maxMessage = 32768
	ioTimeout  = 5 * time.Second
)

var ErrUnavailable = errors.New("credential broker unavailable")

type Request struct {
	Operation  string      `json:"operation"`
	Enrollment agent.State `json:"enrollment"`
	Restore    string      `json:"restore,omitempty"`
}

type Response struct {
	OK         bool        `json:"ok"`
	Enrollment agent.State `json:"enrollment"`
	Restore    string      `json:"restore,omitempty"`
}

func peerUID(conn *net.UnixConn) (uint32, error) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, ErrUnavailable
	}
	var cred *syscall.Ucred
	var sockErr error
	err = raw.Control(func(fd uintptr) {
		cred, sockErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	if err != nil || sockErr != nil || cred == nil || cred.Pid <= 0 {
		return 0, ErrUnavailable
	}
	return cred.Uid, nil
}

func readMessage(r io.Reader, value any) error {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return ErrUnavailable
	}
	n := binary.BigEndian.Uint32(header[:])
	if n == 0 || n > maxMessage {
		return ErrUnavailable
	}
	data := make([]byte, int(n))
	defer clear(data)
	if _, err := io.ReadFull(r, data); err != nil {
		return ErrUnavailable
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(value) != nil || dec.Decode(new(any)) != io.EOF {
		return ErrUnavailable
	}
	return nil
}

func writeMessage(w io.Writer, value any) error {
	data, err := json.Marshal(value)
	if err != nil || len(data) == 0 || len(data) > maxMessage {
		clear(data)
		return ErrUnavailable
	}
	defer clear(data)
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], uint32(len(data)))
	if n, err := w.Write(header[:]); err != nil || n != len(header) {
		return ErrUnavailable
	}
	if n, err := w.Write(data); err != nil || n != len(data) {
		return ErrUnavailable
	}
	return nil
}

func handle(v *credentialvault.Vault, request Request) Response {
	var zero agent.State
	if request.Operation == "get" {
		if request.Enrollment != zero || request.Restore != "" {
			return Response{}
		}
		data, err := v.Enrollment()
		defer clear(data)
		if err != nil {
			return Response{}
		}
		var state agent.State
		if len(data) != 0 && (json.Unmarshal(data, &state) != nil || !state.Valid()) {
			return Response{}
		}
		return Response{OK: true, Enrollment: state}
	}
	if !request.Enrollment.Valid() {
		return Response{}
	}
	if request.Operation != "save-restore" && request.Restore != "" {
		return Response{}
	}
	data, err := json.Marshal(request.Enrollment)
	if err != nil {
		return Response{}
	}
	defer clear(data)
	switch request.Operation {
	case "import":
		err = v.Import(data)
	case "save-restore":
		err = v.SaveRestore(data, request.Restore)
	case "take-restore":
		token, err := v.TakeRestore(data)
		if err != nil {
			return Response{}
		}
		return Response{OK: true, Restore: token}
	case "clear":
		err = v.Clear(data)
	default:
		return Response{}
	}
	return Response{OK: err == nil}
}

// Serve accepts only the provisioned non-root desktop UID. One request per
// connection, serial execution, bounded memory and socket deadlines. The
// caller must supply an already provisioned Unix listener and private vault.
func Serve(ctx context.Context, listener *net.UnixListener, uid uint32, vault *credentialvault.Vault) error {
	if listener == nil || vault == nil || uid == 0 {
		return ErrUnavailable
	}
	defer listener.Close()
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stop()
	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return ErrUnavailable
		}
		func() {
			defer conn.Close()
			peer, err := peerUID(conn)
			if err != nil || peer != uid {
				return
			}
			if conn.SetDeadline(time.Now().Add(ioTimeout)) != nil {
				return
			}
			cancel := context.AfterFunc(ctx, func() { _ = conn.Close() })
			defer cancel()
			var request Request
			if readMessage(conn, &request) != nil || ctx.Err() != nil {
				return
			}
			_ = writeMessage(conn, handle(vault, request))
		}()
	}
}

// Call checks the server's kernel-reported UID before sending any secret.
// For a root-created systemd activation socket the peer is the socket creator.
// A production client must additionally validate the root-controlled path.
func Call(ctx context.Context, path string, serverUID uint32, request Request) (Response, error) {
	var response Response
	dial := net.Dialer{Timeout: ioTimeout}
	raw, err := dial.DialContext(ctx, "unix", path)
	if err != nil {
		return response, ErrUnavailable
	}
	defer raw.Close()
	conn, ok := raw.(*net.UnixConn)
	if !ok {
		return response, ErrUnavailable
	}
	uid, err := peerUID(conn)
	if err != nil || uid != serverUID {
		return response, ErrUnavailable
	}
	if conn.SetDeadline(time.Now().Add(ioTimeout)) != nil {
		return response, ErrUnavailable
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if ctx.Err() != nil || writeMessage(conn, request) != nil || readMessage(conn, &response) != nil || !response.OK || ctx.Err() != nil {
		return Response{}, ErrUnavailable
	}
	return response, nil
}

// SocketPath is fixed by provisioning, never taken from a user-controlled
// configuration or environment variable.
func SocketPath(uid uint32) string {
	return "/run/allmy-remote-credentials/" + strconv.FormatUint(uint64(uid), 10) + ".sock"
}

// CallProvisioned is the production transport boundary. Root controls the
// socket directory, and the system manager creates the per-user socket.
func CallProvisioned(ctx context.Context, request Request) (Response, error) {
	uid := uint32(os.Geteuid())
	if uid == 0 {
		return Response{}, ErrUnavailable
	}
	path := SocketPath(uid)
	for _, dir := range []string{"/run", filepath.Dir(path)} {
		var st syscall.Stat_t
		if syscall.Lstat(dir, &st) != nil || st.Uid != 0 || st.Mode&syscall.S_IFMT != syscall.S_IFDIR || st.Mode&0022 != 0 {
			return Response{}, ErrUnavailable
		}
	}
	var st syscall.Stat_t
	if syscall.Lstat(path, &st) != nil || st.Uid != uid || st.Mode&syscall.S_IFMT != syscall.S_IFSOCK || st.Mode&0777 != 0600 {
		return Response{}, ErrUnavailable
	}
	return Call(ctx, path, 0, request)
}
