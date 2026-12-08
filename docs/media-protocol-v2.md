# Isolated encrypted media v2 — Sprint 3A.5b

Historical protocol fixture: the current paired-device flow uses secure control v3 and server-provisioned session material without a manual code. See [live remote desktop](live-remote-desktop.md).

## Trust boundary

The native Windows remote-view entry point and web viewer require v2; the
coordinator remains restricted to the explicitly enabled loopback TLS harness.
Normal server startup, public origins and Linux presence remain unchanged.
v1 remains for isolated regression fixtures only; secure attachments never
fall back. Encrypted content is confidential against a relay without the
endpoint secret, assuming trustworthy endpoints and viewer code. A malicious
server supplying modified browser JavaScript could steal that secret.
This document records the Sprint 3A.5b isolated protocol. For the later
vendor-independent HTTPS deployment and optional external access hardening,
see [live remote desktop](live-remote-desktop.md). Real-device acceptance
and trusted endpoint distribution remain important. Traffic timing, size, sequence,
dimensions and session/control metadata remain visible; denial of service and
fabricated flow-control ACKs are not prevented.

## Key establishment and consent

Each new local consent dialog generates a fresh OS-CSPRNG 16-byte secret,
encoded as a 22-character canonical unpadded base64url code. Transfer it to
the intended viewer over a separately trusted channel and enter it in the
masked field before local approval. Never send the code to the relay, logs,
URLs, APIs or persistent storage. Do not reuse it or substitute a short PIN,
password, enrollment grant or role ticket.

HKDF-SHA256 uses the secret and the UTF-8 canonical 43-character session ID
as salt; 32-byte separate outputs with info:
- allmy.media.v2/frame/aes-256-gcm
- allmy.media.v2/viewer/hmac-sha256

HMAC-SHA256 over UTF-8 allmy.media.v2/viewer-ready/ followed by the session ID
forms the fixed 32-byte viewer proof. After one-use role ticket authentication,
the relay forwards the proof instead of v1 activation. The agent checks it
in constant time and checks current permission/cancellation before capture.
Wrong/missing proof or mismatched protocol terminates; no downgrade. First
authenticated frame confirms the key to the viewer. The relay cannot derive
keys from the proof. Fresh local default-No consent, visible topmost Stop
indicator, active unlocked physical console, login/device generation binding,
revocation and cancellation remain required.

## Wire format

Negotiate allmy.media.v2 without compression. The original 20-byte v1
header uses version byte 2; length is plaintext JPEG length (1..1048576),
geometry <=1280x720. The payload is AES-256-GCM ciphertext plus 16-byte tag.
Nonce = four zero bytes + nonzero big-endian uint64 sequence. Entire original
header is AAD. One sender and fresh key per session; never resume or reuse a
sequence/key. Relay and viewer reject non-increasing sequences; gaps allowed.
Maximum packet 1048612 bytes; three bounded relay buffers total 3145836 bytes
per session. ACK retains the existing 12-byte flow-control envelope, not
proof of display or authorization. Authenticate before JPEG validation/decode;
one in-flight frame, no ACK for invalid data. Existing rate and timeout limits
remain. Stop on hidden/pagehide/unmount, malformed data, socket failure or
local consent loss. Clear accessible buffers and drop crypto references;
nonextractable browser keys, but no guaranteed OS/runtime secure erasure.

## Cross-platform capture gate

Windows DXGI retains the active primary-display capture, consent, visible Stop,
session and power event guards. Linux Wayland should use ScreenCast
CreateSession, SelectSources (one monitor, no persisted restore token), Start
(native selection/consent), OpenPipeWireRemote (scoped fd and video node).
Validate BGRA/BGRx geometry, stride, buffer sizes and lifetime; close on portal
Session.Closed, local Stop, lock/session switch, PipeWire failure or
cancellation. No XWayland scraping, elevated service or silent approval.
The shared sender accepts a platform-neutral CaptureSource. Linux native
PipeWire capture and real-device verification belong to 3A.5c; no Linux
media capability is advertised now.

Reference: https://flatpak.github.io/xdg-desktop-portal/docs/doc-org.freedesktop.portal.ScreenCast.html

## Acceptance

CI covers encryption/proof, tampering, replay, cross-session keys, bounds,
authenticated TLS integration, revocation, Chromium/WebKit independent Node
crypto fixtures, malformed geometry/tag and ACK suppression. Legacy relay
performance tests remain. Secure real-device performance and independent
security review are outstanding; no production media activation.
