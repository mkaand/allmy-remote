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
