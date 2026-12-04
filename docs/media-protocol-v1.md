# Isolated view-only media contract v1

Sprint 3A.3a implements portable internal primitives only. No routes, runtime wiring, actual media transfer, capture, persistence, schema migration or additional dependency. Existing presence and telemetry remain unchanged.

## Session lifecycle

A trusted coordinator derives the operator login instance identifier (not a cookie or raw credential), enrolled device ID and nonzero control connection generation from authoritative server state. Never accept these identities from request payloads. Only one requested, attaching or active session per device; at most four globally in this initial internal manager. The global bound is provisional and must be reconciled with relay buffer and server memory budgets in 3A.3b. Session identifiers and role tickets are independently generated from 32 random bytes, encoded as unpadded URL-safe base64. An identifier is not a credential.

Requested (60 second consent deadline) -> explicit local approval / Attaching (atomic, 15 second shared deadline for both attachments) -> Active (both tickets consumed) -> terminal. Rejection, cancellation, expiry and termination all remove the entry, clear stored ticket hashes and close Done. Ready is closed only when both attachments succeed; Done always wins, including when Ready is already closed. Terminal entries are not retained. The future coordinator owns cancellation, worker joining, audit and reason classification. No capture before both attachments and a currently valid local approval. No automatic resume.

Tickets are issued once after device-generation-bound approval. The manager stores SHA-256 hashes and consumes each ticket under a mutex. Deliver the agent ticket only on its authenticated control path, viewer ticket only to the matching authenticated login; never put either in URLs, logs or persistent storage. Agent and viewer attachments are separate role-specific methods. A duplicate, cross-role, cross-device, cross-generation, cross-login or expired attachment fails closed. An entry removed on revoke/logout/disconnect cannot be resurrected by a late approval or attachment.

The package does NOT authenticate HTTP requests, enforce current registry state, allocate control generations, verify local OS consent, validate Origin or maintain liveness. Before connecting it to any endpoint, the coordinator must serialize authorization checks with revocation/logout/control replacement and session admission; prevent fresh requests using revoked credentials, expired login or stale generations; call StopDevice, StopOperator, StopConnection and role-specific stop on every terminal event; observe Done for every worker; and run Sweep at least once per second. Manager methods sweep deadlines on access; no autonomous expiry goroutine exists. Close permanently stops admission. The caller must not rely on a snapshot as evidence of ongoing authorization. Pending requests, connections and attempts also require independent transport admission limits.

## Binary message

One complete binary WebSocket message per JPEG frame, no WebSocket compression. Fixed 20-byte header followed by opaque JPEG bytes, unsigned network byte order (big endian).

| Offset | Size | Field |
| --- | --- | --- |
| 0 | 2 | ASCII AM |
| 2 | 1 | Version = 1 |
| 3 | 1 | Reserved flags = 0 |
| 4 | 8 | Sequence (nonzero uint64) |
| 12 | 2 | Width (1..1280) |
| 14 | 2 | Height (1..720) |
| 16 | 4 | Payload length (1..1048576) |
| 20 | variable | Complete JPEG payload |

Maximum message size 1048596 bytes. Exactly the declared payload length, no trailing bytes. Unknown versions/flags, invalid geometry, length mismatch and zero sequence are invalid. Strictly increasing sequence within the authenticated media session; gaps allowed, wrap/replay forbidden. End the session before sequence exhaustion. Session identity and role are bound to the transport, not inferred from the header.

The parser allocates no image buffer and returns a borrowed payload. Header checks do not validate JPEG contents. The receiving decoder must verify actual JPEG dimensions and bounds before full decode; relay does not decode or transcode. Apply the message size limit before reading/allocating, independent rate admission (10 FPS cap), a bounded latest-frame queue, and bounded socket/library buffers in the relay. A sender must copy borrowed encoder bytes into owned bounded storage before asynchronous use.

## Next transport gates

Proposed initial media write deadline 3 seconds, ping interval 5 seconds, liveness timeout 15 seconds; static screens do not imply disconnection. Exact control envelope and admission policy must be reviewed with existing control protocol compatibility. No media on legacy clients. No public endpoint, proxy exception or deployment. TLS protects links only; reviewed authenticated E2EE, endpoint trust, MFA, origin isolation, signed distribution and real-device acceptance remain production gates.

## Sprint 3A.3b relay contract

The isolated Hub owns its Manager, pending/active/draining slots (maximum four, one per device), accepted sockets, per-session workers and cancellation. Admission, role identity, Origin, exact upgrade policy and serialization with authoritative app logout/revoke/control generation remain obligations of the future coordinator. A successful attachment transfers socket ownership to the Hub; a rejected socket remains the caller's responsibility. No production server constructs a Hub or registers a media route. The only HTTP endpoint fixture is test code using loopback TLS and fixed synthetic credentials. Never substitute fixture auth for application auth. Pending expiry is swept once per second; no new session on a draining device until workers are joined and buffers cleared.

Negotiate WebSocket subprotocol allmy.media.v1 and disable compression. Agent sends only complete v1 binary JPEG messages; viewer sends only the 12-byte binary acknowledgment: ASCII AM, version 1, byte 1 (ACK type), nonzero big-endian uint64 sequence. Viewer sends exactly one matching ACK after processing or discarding the frame, not merely when the socket receives it. ACK is flow control, not proof of display or peer honesty. The relay will not write another frame until the current ACK is received; stale/unsolicited/malformed ACK terminates. This bounds compliant viewer backlog despite TCP buffering. RTT plus processing time limits effective FPS; use latest pending frame rather than increasing the window. Browser ACK and geometry validation are 3A.4 requirements.

One reader, one replaceable pending packet, one writer, three reusable buffers of 1048596 bytes each per active relay (3145788 bytes, about 3 MiB; four relays at most 12583152 bytes in these explicit buffers). These figures exclude socket, TLS, WebSocket library, goroutine, Go runtime and peer memory. Stream read into fixed storage, check message limit and exact length; no image decode or persistence in relay. Application buffer clearing is best-effort, not secure erasure of OS/runtime copies. Sustained 10 frames/s with token-bucket burst allowance two; exceeding admission terminates, congestion replaces the pending frame. Quality and dynamic frame-rate adaptation are deferred. Message body read and write deadline 3 seconds; viewer ACK deadline 3 seconds after write; ping every 5 seconds with 10-second pong timeout. Static content is allowed without media frames. Any worker failure cancels and joins peers, closes sockets, removes the session. Bytes already sent or in flight cannot be retracted. Real network admission, auth and resource limits outside this component remain integration gates.

## Sprint 3A.3c sender and activation

The relay sends one binary activation message to the attached agent after both role tickets are consumed: four bytes ASCII AM, version 1, type 2. No other application message is allowed server-to-agent on media. The sender waits at most the attachment lifetime for this exact message, then rechecks its current local permission and cancellation before initializing capture. Relay stop and connection loss cancel the sender; independent ping/pong detects silent failure. A 3-second bounded synchronous write uses owned storage, with no asynchronous frame queue or automatic reconnect. The sender paces frame starts at no more than 10/s, drops early frames, and checks permission before and after encoding. The capture source must honor cancellation. Explicitly cleared application buffers do not establish OS/runtime secure erasure.

Proposed agent attachment request is GET /api/v1/media/agent at the saved WSS origin, no query, device Bearer credential, X-AllMy-Media-Session and X-AllMy-Media-Ticket headers, exact media subprotocol, compression disabled and no redirects. The normal server does not register this route in this slice. A native UI-thread entry point requires fresh local default-No confirmation, visible topmost Stop indicator, active unlocked physical console, WTS/power notifications, and a trusted approval callback that obtains a newly issued ticket after consent. No local/remote capture overlap. The callback must be bound to the current control generation and deadline; authenticating and dispatching actual requests, authoritative operator/device revalidation, admission and stop propagation remain the next integration gate. No public route or deployment.
