# Roadmap

## Current direction: cross-platform development (December 2026)

Windows and Linux are developed in parallel from a shared agent core; Zorin OS
is the Linux reference target. Windows remains a first-class platform.
The following roadmap supersedes the original Windows-first sequence below.

| Milestone | Deliverable | Status |
| --- | --- | --- |
| 3A.4 | Responsive dashboard, isolated viewer, automatic updater and retention | Accepted; production media disabled |
| 3A.5a | Linux presence, native GTK3 GUI, shared enrollment, telemetry, tray, keyring, startup; Windows regression protection | Accepted: server 89, Linux agent 89.1, pairing, telemetry, reboot autostart, native unlock and tray integration; owner waived cold boot. Locked OS keyring may need explicit unlock; visual theme/tray inspection not performed. |
| 3A.5b | Shared media security, consent, session lifecycle, authenticated end-to-end confidentiality; Windows DXGI review and Linux portal/PipeWire feasibility | Isolated v2 encrypted sender/relay/viewer implementation; CI and real-device acceptance pending |
| 3A.5c | Real Windows and Linux remote viewing from desktop and mobile browsers; authorized live dashboard preview; integrated resource and recovery checks | Planned; public enablement separately approved |
| 3B | Authorized keyboard and mouse input on both platforms | Planned |
| 4 | Universal Clipboard, explicit per-device consent; text first | Planned |
| 5 | Zero-touch client updates and digitally signed distribution, Windows/Linux | Planned; owner approved |
| 6 | File transfer and file manager | Planned |
| 7 | Terminal and device monitoring | Planned |
| 8 | ARMv6 lightweight agent | Planned |
| 9 | Mobile and PWA refinements | Planned |
| 10 | Performance optimization | Planned |
| 11 | Security hardening | Planned |

### Sprint 5: zero-touch client updates (owner-approved)

After initial installation, routine approved client releases must be discovered, downloaded, verified, installed and restarted automatically without user interaction, elevation prompts or manual file replacement. Windows and Linux remain first-class platforms. Use a trusted signed release manifest, signed distribution, cryptographic hash checks, platform/version/revision identity, monotonic version policy and authenticated trust/key rotation. Reject tampered, unsigned, replayed or incomplete releases. Preserve pairing credentials, device identity, settings and startup preferences; defer replacement while an authorized remote session is active, and safely resume after it ends. Use transactional replacement and automatic recovery/rollback to a verified compatible release on failure; do not weaken OS security or silently escalate privileges. Expose update state in the agent/dashboard. The installation layout, signing/key lifecycle, retry/recovery behavior and safe update protocol require separate design and acceptance before implementation. Current CI artifacts remain unsigned and manual installation only.

### Client release policy

Every client build run must produce both Windows amd64 and Linux amd64
GUI and CLI binaries, even if the change affects only one platform.
All supported targets must use the same version and source revision.
Each platform artifact carries SHA256SUMS and BUILD-INFO. The complete
agent-release-manifest is produced only after all platform artifacts have
passed their jobs and identity/checksum verification. An incomplete set is
not a completed client release. A partial job rerun that creates mixed build
attempts must not be treated as a unified release; rerun the entire workflow.
New supported targets must be included in this gate.
Preview artifacts are unsigned and do not constitute an approved production
release or an automatic client update. Independent agent/server publication
remains a future CI optimization.

The dashboard's desktop placeholder is not a live preview when media is
disabled. Windows already has local Diagnostics capture and isolated remote
sender code. The next user-visible milestone is authorized real-device
remote viewing, not cosmetic duplication of the placeholder. No capture
outside an authorized session, no persistent screenshot history and no
unattended capture are approved.

## Historical roadmap (original design baseline)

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

## Current owner decisions (2026-12-13)

- OP-85 Remote Terminal remains active, including separately authorized
  Administrator/root mode. No production activation before acceptance.
- OP-86: [TPM credential resilience](tpm-credential-resilience.md), separate
  backlog item after OP-85. Preserve the existing security policy pending review.
- Public release naming moves to v0.2.1, v0.2.2, v0.2.3, etc. See
  [stable release transition](stable-release-transition.md). No further
  preview-named public release; no publication until transition gates pass.

## Current release scope (owner decision, 2026-12-14)

v0.2.1: Dashboard, Standard Terminal (ordinary user), coordinated Windows/Linux agent updates and stable server transition. Elevated Terminal launcher/switch/activation are deferred to a separate block, not deleted or accepted. Existing isolated helper code is not a production feature. Preserve the disabled defaults, explicit local authorization and independent release/production approval gates. No new preview-numbered public releases.
