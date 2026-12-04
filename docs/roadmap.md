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
