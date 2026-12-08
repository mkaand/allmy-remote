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

## Proxy activation contract

The application supports any correctly configured HTTPS reverse proxy. No
Cloudflare account, external identity provider, special viewer assertion
header or additional authentication service is required. Enable supervised
viewing with:

```yaml
environment:
  ALLMY_ORIGIN: https://remote.example.com
  ALLMY_TRUSTED_PROXY_IP: <actual immediate private proxy peer>
  ALLMY_MEDIA_ENABLED: "true"
```

The existing backend listener must remain private. Use a trusted TLS
certificate, forward the exact configured Host, overwrite
`X-Forwarded-Proto` from the actual HTTPS connection, and support HTTP/1.1
WebSocket upgrades. For example, a dedicated Nginx HTTPS location can use
`proxy_set_header Host $host;`, `proxy_set_header X-Forwarded-Proto $scheme;`,
`proxy_http_version 1.1;`, `proxy_set_header Upgrade $http_upgrade;`, and
`proxy_set_header Connection $connection_upgrade;` with the standard
http-context Upgrade map. Adapt the Host setting for a non-default port.
Do not accept forwarding chains or publish the backend port.

Viewer authorization uses the application's secure session cookie, exact
Origin, current login, and one-use ticket. Agent authorization uses the
enrolled device bearer credential and current control-connection binding.
No external identity header, including the former
`X-AllMy-Verified-Viewer`, grants authority. Viewer proof and explicit
local consent remain mandatory before capture. External access policies,
MFA, VPNs and origin restrictions are optional deployment hardening. If an
edge policy is used, direct origin access can bypass that policy unless
the operator independently restricts it; application authentication and
media consent still apply. The application does not verify external JWTs.

Media stays off unless explicitly enabled. For existing automatic-updater
installations, use the media-aware updater and deliberately repin the
validated Compose fingerprint under the maintenance lock; do not disable
drift detection. See automatic-updater.md.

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
- Verify private backend binding, trusted HTTPS forwarding and application authorization. Test any optional edge policy and its origin restrictions separately.
- Measure active FPS, encoding time, resource use, bandwidth, latency where
  measurable, and concurrent-session memory under the existing server cap.
- Confirm desktop, iPhone and iPad usability and one-time-code transfer.
- Review endpoint/browser-origin trust and unsigned client distribution. Additional MFA and independent security review are recommended for deployments requiring stronger protection.

Remote input, clipboard, unattended access, permanent permission restore,
and automatic signed client updates are outside this milestone.
