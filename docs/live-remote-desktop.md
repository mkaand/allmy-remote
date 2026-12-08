# Live remote desktop: Sprint 3A.5c (development preview)

This is a view-only, supervised implementation. Production media remains
disabled by default. No hardware or deployment acceptance is implied.

## Native Linux capture

The GTK agent probes the local unlocked Wayland login and the desktop portal's
monitor-sharing support without requesting permission. If unavailable at
connect time, it remains a presence agent; reconnect after resolving the
desktop session. The CLI remains presence-only. The desktop agent requests
explicit local approval, shows the one-time secret, and exposes a separate
Stop window before obtaining the media grant. After successful encrypted
viewer proof, the screen-cast source creates a transient portal session,
requests one monitor, starts native selection/consent, and consumes only the
portal-provided PipeWire remote FD and authorized node. It never connects to
an unrestricted PipeWire instance, restores permission or captures via X11.

The source accepts bounded BGRA/BGRx shared-memory frames, copies rows only
after validating geometry, pitch, offsets and mapped lengths, and feeds the
existing synchronous encoder. Invalid buffers, portal closure, cancellation,
PipeWire failure and an inactive/locked/remote login terminate capture. The
GNOME/Wayland lock behavior and Stop visibility require real-hardware
verification. The GTK keep-above hint is not a guarantee on Wayland.

## Proxy activation contract (not enabled)

The optional application setting `ALLMY_MEDIA_ENABLED=true` requires an
explicit `ALLMY_TRUSTED_PROXY_IP` and a non-loopback HTTPS origin. It must
not be set in production until the owner approves activation after the
acceptance gates. Existing compose/updater defaults are unchanged.

The reverse proxy must isolate the upstream listener, validate the public
host and TLS boundary, overwrite `X-Forwarded-Proto: https`, remove any
client-supplied `X-AllMy-Verified-Viewer`, and insert exactly
`X-AllMy-Verified-Viewer: 1` for browser operator requests only after
cryptographically verifying the configured access policy (including issuer,
audience, signature, expiry and required MFA). Do not copy unvalidated
Cloudflare headers or trust incoming forwarding chains. Agent routes require
enrolled device bearer credentials, current connection binding and
single-use tickets; no browser Origin is accepted on those routes. The
browser additionally requires current application login and exact Origin.
The application does not independently verify Cloudflare Access JWTs;
correct trusted-proxy implementation and external bypass-negative testing
are mandatory before enabling this option.

Public media negotiation uses secure control v2 and media v2 only. Plaintext
fixtures remain isolated to the loopback TLS harness. New native clients
offer secure control while preserving telemetry fallback for a disabled or
older server. Browser HTTPS and visibility guards remain in addition to
server authorization.

## Acceptance gates

- Both platform builds and encrypted synthetic lifecycle tests must pass.
- Install matching verified Windows/Linux artifacts; no developer toolchain
  on real devices. Test portal consent, proof, stop/lock, session switch,
  disconnect, logout/revocation, and resource recovery.
- Test the proxy trust boundary and denied origin-bypass cases independently.
- Measure active FPS, encoding time, resource use, bandwidth, latency where
  measurable, and concurrent-session memory under the existing server cap.
- Confirm desktop, iPhone and iPad usability and one-time-code transfer.
- Review endpoint/browser-origin trust, MFA, unsigned client distribution
  and any remaining independent security review requirements.

Remote input, clipboard, unattended access, permanent permission restore,
and automatic signed client updates are outside this milestone.
