# Roadmap

| Sprint | Deliverable | Status |
| --- | --- | --- |
| 0 | Architecture, threat model, technical specification, repository bootstrap | Design baseline complete |
| 1 | Core, web dashboard skeleton, authenticated device enrollment | In progress (1E deployment candidate and acceptance) |
| 2 | Windows agent and telemetry | 2A branding and 2B presence-only agent; 2C dashboard customization, Windows GUI/tray, optional user logon startup, telemetry and agent access policy |
| 3 | Windows view-only desktop, then authorized input | Planned |
| 4 | Universal clipboard: text first, then richer formats | Planned |
| 5 | Zorin OS native agent | Planned |
| 6 | File transfer and file manager | Planned |
| 7 | Terminal and device monitoring | Planned |
| 8 | ARMv6 lightweight agent | Planned |
| 9 | Mobile Safari and PWA | Planned |
| 10 | Signed updates and rollback | Planned |
| 11 | Security and performance hardening | Planned |
| 12 | Authorized managed-device integration | Deferred |

## Acceptance policy

Use scope-specific automated tests, code review, and manual device acceptance. Every update documents what changed, what to test, and expected results. Do not repeat unrelated tests unless regression risk warrants it. Do not describe a planned feature as implemented. Update README whenever user-visible features change.

Initial test target is a single Windows 11 x64 host; additional platforms must not block the initial vertical slice. Production deployments must wait for security and acceptance gates.

## Sprint 3A breakdown

3A.1: approved design direction ([architecture and security](remote-desktop-view-only.md)); documentation only. 3A.2: local native capture prototype. 3A.3: isolated secure media transport. 3A.4: responsive browser viewer. 3A.5: security/performance acceptance. All implementation milestones remain planned until independently verified. 3B authorized input follows view-only acceptance.

## Candidate: dashboard device thumbnails

For review in 3A.4 after secure media transport: responsive device-card thumbnails derived from a locally authorized active view session, with compact layout on mobile, grid layout on desktop, timestamp/status and an explicit unavailable placeholder. Default off outside authorized viewing; no background capture, persistent screenshots or stale offline image retention without separate explicit policy approval. Reuse bounded media rather than additional capture pipelines; enforce authorization, revocation, logout cleanup and reviewed confidentiality design. This is a candidate, not an implemented feature or approval for unattended snapshots.

## Sprint 3A.3 implementation sequence

- 3A.3a: internal bounded session manager and binary protocol; no network routes or agent integration.
- 3A.3b: isolated authenticated media relay, bounded flow control and synthetic peer tests; default disabled.
- 3A.3c: authorized Windows capture integration with visible consent and stop; no unattended capture.
- 3A.4: responsive viewer and dashboard device cards; preserve existing CPU/RAM/system-drive colored bars, IP masking, device management, enrollment and theme controls. Authorized active-session thumbnails only. Move local preview to Diagnostics in a subsequent agent UI revision.

3A.2d is closed as partial measurement: functional local preview 24/24 passed, clean-start idle passed, earlier idle working set failed, sustained active and post-capture recovery not measured. Keep resource recovery and end-to-end performance open for 3A.5; no new manual benchmark in 3A.3a.

### Relay and synthetic performance gate

3A.3b adds an isolated WSS relay and CI synthetic workload/recovery. The authoritative application auth/control integration and real capture remain gated; 3A.4 viewer implements the bounded ACK protocol and existing approved dashboard design. 3A.5 retains real-device security/performance acceptance, including unresolved 3A.2d active/recovery measurements.

### Windows integration split

3A.3c first slice: isolated native sender and consent/Stop entry point, no live control dispatch or media route. Remaining 3A.3c: authenticated isolated coordinator, current device generation and login lifecycle, explicit local request/approval dispatch, route admission and end-to-end synthetic verification. Do not mark 3A.3c accepted until the remaining integration is complete. 3A.4 viewer and dashboard remain the final development stage before the planned 3A.5 security/performance acceptance handoff.

### Authenticated control integration

3A.3c2 connects real login and enrolled current control generation to the isolated relay and native GUI request dispatch; media remains disabled in normal runtime. 3A.4 is the next viewer/dashboard development stage, including approved Diagnostics change. Do not deploy public media until the separately approved 3A.5 acceptance gates. The planned chat handoff remains after 3A.4.

### Sprint 3A.4 dashboard and viewer

Responsive two-column/single-column device grid, active-session-only canvas, expand/reduce and Stop, explicit server capability gating and native Diagnostics entry. Performance work removes the sequential startup session request, reuses equal registry snapshots, and revalidates immutable embedded public assets with ETags. Existing AllMy Theme Controls and stored Light/Dark/Auto preferences remain. CI includes browser readiness/transfer/request-count measurements and synthetic JPEG viewer lifecycle. No production enablement or deployment; handoff before 3A.5 after software CI acceptance.
