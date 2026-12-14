# Acceptance and performance criteria

All numbers are initial engineering budgets, not achieved benchmarks. Report hardware, OS, workload, duration, versions and measurement method. Use the first Windows host as the real-device baseline. Mock devices are labeled and never substitute for real hardware tests.

| Area | Proposed target or check |
| --- | --- |
| Core idle | <1% of one logical CPU, <100 MiB process RSS excluding page cache; measure rather than assert |
| Windows agent idle | <1% of one logical CPU and <50 MiB working set |
| Linux x64 / ARMv6 idle | <1% CPU, <30 / <15 MiB RSS respectively; defer until hardware exists |
| Idle screen pipeline | Zero capture/encode activity and zero media traffic |
| First desktop profile | 720p, 10 FPS target when content changes; record latency, FPS, bandwidth and CPU |
| Active desktop usability | Record p50/p95 input-to-visible-response latency and frame age under repeatable workload; set final threshold after baseline |
| Recovery | Disconnect, revoke or local stop releases input and resources; stale heartbeat transitions offline |
| Clipboard | No duplicate loop, no stale replay, bidirectional Unicode text; no payload logs; pause and revocation enforced |
| Resource bounds | Slow consumers, invalid messages and oversized payloads cannot create unbounded queues |
| Privacy | No private deployment data in diff, Git metadata (use GitHub noreply), workflow output or public assets |

Measure idle for at least 5 minutes after warmup, CPU as process CPU seconds / wall seconds * 100 (one logical core = 100%), memory as working set on Windows or RSS on Linux; report mean and peak. Test active desktop with idle screen, scrolling and window movement; measure on both local and remote path when available. No server transcoding by default. Adjust budgets only with documented measurements.

## Sprint 1 exit criteria

- Reproducible build, scoped automated checks, clean shutdown and health/readiness.
- Authentication and unauthorized-request rejection verified; expired/used enrollment rejected; revoked device cannot reconnect.
- Mock agent enrollment, heartbeat, offline transition and dashboard rendering pass.
- README lists actual implementation and limitations. No installer or production claim.
- Manual acceptance: operator signs in, sees clearly labeled mock device, verifies online/offline and revoke, checks mobile/desktop theme. Real Windows agent acceptance follows in Sprint 2.

Each change gets focused tests and a concise manual checklist when there is a user-facing feature. Avoid repetitive unrelated testing. A public stable release requires actual device acceptance and security gates.

## Isolated deployment candidate

Automated gates include a persistent Compose fixture (container removal/recreation, admin login, revoked-device state, loopback binding and runtime restrictions), and Chromium/WebKit browser checks via test-only loopback HTTPS. WebKit automation is not an actual iPhone Safari test. Follow [manual deployment acceptance](deployment-preview.md) after deploying to an approved isolated host. Only mark Sprint 1 accepted after these manual checks and recorded resource measurements; production remains blocked.

## Sprint 2B first hardware acceptance

Before upgrading, stop the preview and back up its private SQLite volume, verify restoration, and retain the previous image. Schema 3 preserves existing devices as mock and stores the declared Windows platform. A downgrade after migration requires restoring the pre-migration backup. Check a Windows x64 CI build and DPAPI round trip, then pair a single authorized NUC via hidden grant input, start the foreground agent, verify Windows/online and manual Refresh, wait for at least two heartbeat intervals, stop and verify offline, restart and verify online without re-pairing, revoke and verify reconnection is rejected, then unpair locally. Measure process CPU and working set for five minutes after warmup. Confirm no service, startup, elevation or remote-control capability. Cloudflare/browser access policy is separate from agent credentials. Do not weaken it to make a test pass.

## Sprint 2C1 acceptance

Verify transparent branding in light, dark and automatic themes on desktop and mobile. Delete only an explicitly revoked test entry after confirmation; cancel preserves the record. Active and offline authorized devices must reject deletion. Verify the deleted credential still cannot connect, the registry slot is freed, and an unrelated online device remains connected. No database migration is required for this increment.

## Device customization acceptance

Back up schema 3 before migration to schema 4. Verify existing IDs, names, platforms, credentials and revoked state are retained with Automatic icon default. Rename an online device and select Mini PC or another icon; verify live connection remains authorized, refresh and reload retain both values, cancel does not modify metadata, and revoked or unauthorized requests cannot edit. Test persistence after restart and responsive keyboard-accessible icon selection.


## Sprint 2C native Windows GUI acceptance

Stop the old console process without unpairing. Extract the two unsigned preview binaries to a stable user-owned directory; launch only the GUI. Verify existing pairing, server origin and online status without issuing a new grant. Verify the embedded icon in Explorer, window and notification area; close and minimize hide to tray, open restores, Disconnect goes offline, Connect reconnects, Exit terminates and releases the local lock. The console binary must continue working after GUI Exit. Verify startup is initially disabled, opt-in prompts for confirmation, the current user's Run entry is quoted, disabling removes it, and a normal sign-out/sign-in starts the GUI in the tray only when enabled. Do not sign out during an active remote management session. Verify pairing and unpair with a separate test record only; unpair disables startup, and dashboard revoke remains required. Confirm denial after revoke, reconnect after network disruption, no elevation or service. Measure idle CPU and working set for five minutes. CI checks the resource loader and startup command construction; it does not replace interactive Windows tests. No schema or server deployment change in this increment.

## Native GUI modernization acceptance

Inspect the paired and unpaired layouts, light/dark/auto colors, readable typography, keyboard focus, standard and high-DPI display, theme persistence, tray preference persistence, and toggle Auto-Start while connected. Verify unchanged DPAPI enrollment, tray open/close, connection/reconnect and Exit. Re-measure idle CPU and working set. CI checks palette selection but does not establish actual visual quality or Windows interaction.

## Native GUI polish acceptance

Verify the wide dashboard logo in both themes, transparent background and proportional DPI scaling. Inspect on/off switch edges at 100%, 125% or 150% scaling, and verify Auto appearance, Tray icon and behavior, existing enrollment and unchanged connection controls. Compare idle working set against the original budget. Automated checks verify exact logo bytes, raster dimensions and antialiased switch pixels; they do not replace the real Windows visual check.

## Live utilization acceptance

Verify old agent remains online against the updated core and new agent connects to old core without telemetry. Verify CPU, RAM and system-drive usage against Windows Task Manager/drive properties after at least two heartbeat intervals. CPU is interval-averaged; RAM and disk use different accounting from some Windows UI views. Test zero and missing measurements, rejection of malformed payloads, disconnect/revoke and absence of IP values in list responses. Reveal Internal IP only with operator session, hide independently, Refresh and F5 reset masking. No external address is claimed until proxy trust and explicit configuration are verified. Measure agent CPU and memory again. No database migration required.

## Compact dashboard acceptance

Browser CI verifies a single-row three-card overview at 320, 390, 560 and 1280px, no horizontal overflow, and visible native telemetry progress bars with synthetic 0%, 32% and 100% samples in both themes. Offline cards must have no determinate progress values. Real iPhone Safari and desktop visual acceptance remain required. No protocol, database or agent changes in this increment.

## Optional external IP acceptance

With the default configuration the external IP remains unavailable. In the reviewed proxy deployment, prove the immediate peer and overwritten header, including rejection of spoofed client headers. Verify the observed external IP against the actual authorized agent connection's egress address; verify reveal/hide, copy, Refresh/F5 masking, no raw IP in the list, and offline/revocation removal. The existing agent is sufficient; no new agent download or database migration. Verify dashboard access controls separately from IP disclosure.

## Automatic recovery acceptance

Confirm the persistent deployment has Docker enabled at boot and effective `unless-stopped` policy. On the authorized Windows agent, keep the same saved enrollment, test a controlled server interruption/recovery and a separately approved real reboot; no manual Connect or Pair should be necessary. CI simulates repeated transient and access-denied responses including redirects before recovery, validates bounded jitter intervals and cancellation, and verifies revoked credentials never reconnect. Test Disconnect and Exit during backoff, and Windows startup independently. The isolated preview retains its explicit restart policy. Do not weaken TLS, Access or credential checks for recovery.

## Versioned native agent polish

Verify the GUI footer and tray tooltip identify the installed preview build; the console `--version` must match the same CI artifact and work without enrollment access. Each CI run/attempt must have a distinct build version. Inspect Segoe UI typography, buttons, logo and switch rendering in light/dark/auto at normal and high DPI. Logo raster allocation regression and existing edge/aspect tests run in Windows CI. Remeasure five-minute total working set, private working set, private bytes and CPU after replacing the EXE; the total working-set target remains below 50 MiB. Preserve startup, pairing and reconnect behavior. No server deployment required.

## Sprint 3A view-only acceptance (planned)

Follow [the design](remote-desktop-view-only.md). 3A.1 acceptance is documentation review and normal CI only; no device or deployment test is required. 3A.2 verifies a locally authorized capture on real Windows, correct geometry/rotation/cursor behavior, repeated start/stop, lock/access loss and native resource release. 3A.3 tests wrong operator/device/role, missing or expired consent, replay, revoked credentials, origin mismatch, stop/approve races, oversized or malformed frames, slow consumers, disconnect/logout/expiry, server restart and no automatic screen restart. Verify bounded memory and uninterrupted control traffic; inspect logs/storage for payload leakage. 3A.4 tests responsive desktop Chromium and WebKit plus real iPhone Safari, bounded decode and cleanup. 3A.5 measures five-minute idle baseline and repeatable active workloads; initial active targets are <10% total host CPU, <100 MiB agent working set, <300 ms mean capture-to-display on a documented test path, 720p/10 FPS when changing. Record p50/p95, traffic and actual resource usage. No input capability, no Internet media and no production release until the independent security gates and user approval pass.

## Sprint 3A.2a native capture engine

Core CI checks bounded raw BGRA geometry, row pitch and copying; Windows CI also checks amd64 native structure layouts, texture validation, HRESULT classification and cancellation before capture. CI does not initiate screen capture or require a GPU. Before connecting the engine to any executable, verify local consent, visible indicator, session lock/switch cancellation, local stop, and non-admin hardware capture on an authorized interactive Windows desktop. Reject rotated outputs, protected content and unsupported geometry in this initial engine; separate cursor composition, scaling, JPEG encoding and local preview remain later increments. Measure real GPU resource release and latency, including driver behavior; do not claim hardware acceptance from CI.

## Sprint 3A.2b frame processing

Portable capture tests verify input geometry and exact BGRA length, channel order and opaque alpha, bilinear sampling, aspect-ratio fitting and no upscaling, JPEG decode dimensions/colors, hard payload rejection without partial output, scratch reuse and clearing, consumer errors and reentrant-call rejection. Windows CI runs the same tests plus a short synthetic benchmark at 720p, 1080p, 1440p and 4K native input. Report measured ns/op, B/op, allocs/op and JPEG-B; runner results are not NUC performance or real screen-content bandwidth. No executable integration, screenshot files, network media or real capture test in this increment. Hardware acceptance and session lifecycle remain pending.

## Sprint 3A.2c local preview

CI tests bounded JPEG decoding, display fit, process CPU math and scratch cleanup using synthetic data only. On authorized interactive Windows, verify default-No consent; no capture on startup/connect/denial; visible local-only indicator and Stop; actual JPEG decode and live delivered-frame FPS, encode duration, size, process CPU and working set. Check Light/Dark/Auto and high DPI, preview close/minimize, main window hide/minimize, disconnect, exit, display changes, Windows lock/session switch/suspend and DXGI errors; each must cancel and clear the preview without auto-restart. Confirm no payload network traffic or files and no changes to pairing, presence, preferences or startup. Test repeated start/stop, resource recovery and real desktop performance in 3A.2d. No public remote media gate is satisfied by local preview CI.

## Sprint 3A.3a isolated media contract

Portable tests exercise fixed binary header vectors, opaque payload length bounds, sequence replay/wrap rejection, parser fuzz seeds, missing/wrong consent, device generation and operator binding, role-bound ticket consumption, exact expiry, global and per-device capacity, logout/revoke/disconnect/shutdown and concurrent stop/approve/attach. Run under the existing Core race-test gate. No HTTP route or capture connection exists yet; authoritative identity validation, origin checks, rate limiting, periodic expiry, real socket backpressure, payload leakage checks and real-device security acceptance remain later gates. Record 3A.2d performance as partial; do not repeat standalone manual benchmarks in this increment.

## Sprint 3A.3b isolated relay acceptance

Core CI race tests exercise fixed latest-frame buffer bounds/clearing, rate admission, loopback TLS transfer, wrong-role/replayed tickets, invalid/oversized/replayed/text frames, wrong ACK, slow/no-ACK viewer, disconnect and half-attached revoke. A bounded fuzz run exercises frame parsing. Dedicated non-race Linux CI runs a 30-second changing synthetic 720p BGRA -> existing JPEG encoder -> TLS relay -> JPEG geometry check/decode workload and five-second recovery. Report delivered FPS, JPEG mean/peak, payload throughput, encode and generate-to-decode p50/p95/max, combined process CPU (one logical and normalized), sampled mean/peak RSS and heap, goroutines and shutdown/recovery. No forced GC. No NUC-specific acceptance thresholds applied to shared synthetic process metrics; exact wire/lifecycle failures fail CI. Real DXGI, Windows Working Set/handles, browser display latency, actual app auth/Origin/revocation and Internet security gates remain unverified. No manual test in this increment.

## Sprint 3A.3c sender slice acceptance

Core race tests and Windows agent tests exercise denied local permission, no capture before relay activation, synthetic BGRA encode over loopback TLS to a real Hub and viewer ACK, revoke cancellation, canceled context and invalid activation. Windows CI compiles the internal GUI consent/indicator integration; it does not call native DXGI or display a real consent dialog. Existing local preview and legacy presence checks remain. Actual control coordinator and endpoint authentication, real visible consent, lock/minimize/stop behavior and hardware performance remain pending; no additional manual benchmark in this slice.

## Sprint 3A.3c2 acceptance

Core race CI exercises real login, enrollment, negotiated agent heartbeat, operator request, invalid cookie/Origin/key, no ticket before consent, no capture before viewer attachment, one-time viewer ticket, synthetic BGRA-to-JPEG transfer and revoke teardown over actual loopback TLS. Normal server has no media route; public origin cannot enable isolated media. The test supplies synthetic local consent/capture, not a native Windows UI interaction. The Windows build and existing sender tests remain gates. Additional tests exercise replacement login, logout, disconnect and stale control key rejection. Active-login expiry, full attachment replay, browser behavior and native UI behavior require further regression coverage at 3A.4/3A.5; no production access or new hardware benchmark. Keep Phase B/C NUC benchmark partial.

## Sprint 3A.4 acceptance

The dashboard authenticates with one initial registry snapshot (401 returns to login); no initial session API or idle media request. Static revalidation tests require 304/no response body for unchanged public assets and no-store for HTML and API. Chromium/WebKit tests report three authenticated reloads (ready_ms, TTFB, DOM timing, resource transfer bytes, decoded JS size, request count) and assert one startup registry request, no idle media and a generous 10-second CI readiness guardrail. Existing theme, enrollment, editing, revoke/delete and mobile layout checks remain. A loopback synthetic WSS peer supplies a valid baseline JPEG frame and a mismatched geometry frame, checks one binary ACK, expand/reduce, explicit stop and canvas removal. This browser fixture is not the application-authentication integration test; real login/agent/Hub TLS remains separately covered by the 3A.3c2 Go tests. Native Diagnostics is compiled, not manually exercised. No production load-time comparison, no physical NUC Phase B/C or Safari device acceptance claimed.

## Sprint 3A.4.1 adaptive dashboard layout

A single enrolled/listed device fills the dashboard grid and uses a horizontal media/details layout above 720 CSS pixels. At or below 720 CSS pixels it preserves the stacked card. Two or more listed devices use the existing two-column wide / one-column narrow grid. The existing 16:9 image, masked IPs, metrics, controls and single viewer instance are preserved. Chromium and WebKit validate one, two and three synthetic cards at phone, tablet and desktop widths, Light/Dark appearance, breakpoint boundaries, no horizontal overflow, geometry, and no additional idle canvas. An active synthetic viewer is resized without starting another session. No server, schema, media policy or dependency changes. Actual tablet/phone visual acceptance remains a separate check.

## Sprint 3A.4.2a publication

Offline publication unit tests cover release identity, OCI contract, manifest digest and single-platform validation, write-once aliases, public access, stale master, previous sequence rejection and discovery-last retry. Core smoke verifies embedded server identity and all seven disabled media endpoints. Master-only artifact exports the tested image; publication loads and verifies its image ID and registry manifest before publishing discovery. Actual public registry and digest acceptance requires the master job; no host installation in this phase. See [release publication](release-publication.md).

## Sprint 3A.4.2b automatic updater

Offline tests cover no-update and check-only, successful journaled update, apply/verify failure, rejected digest and sequence replay, interrupted and committed transactions, failed recovery, changed schema and configuration drift, manifest/image identity. The Compose CLI test validates the actual normalized JSON and rejects unsafe port, volume, network, privilege, build, restart, mount and environment changes. Host sandbox, actual read-only WAL, real container identity, actual update and rollback/recovery remain separate isolated VPS acceptance gates. No automatic backup/restore or migration. See [automatic updater](automatic-updater.md).

The full nonsecret normalized Compose 2.38.2 JSON from CI #69 is retained in tests/fixtures/compose-2.38.2-ci69.json. Regression tests replay it directly, check inherited null fields and empty IPAM equivalence, verify image-only fingerprint invariance and reject 28 unsafe mutations. The real CLI contract independently exercises 20 rejected drift cases. No production configuration is included.


Sprint 3A.4.2b.1: Codex #025 found manifest-based Docker IDs on the target containerd store. Model regression tests cover reported release 67/71 digest pairs in both stores, explicit store detection, wrong-store IDs, local and running manifest descriptors, immutable references and old-state rejection. These are modeled inspect fixtures based on the reported digest values, not full host captures. Actual containerd runtime and isolated update/recovery acceptance must be rerun. CI publication remains classic-only with an explicit fail-closed backend gate.


Sprint 3A.4.2b.2: single-image retention uses a durable bounded cleanup queue before journal removal. Only verified retired immutable references are removed without force or parent prune, with active identity, registry, alias and all-container checks. Unit tests cover successful commit/rollback/recovery, cleanup deferral and retry, check-only, preflight failure and pending journal protection. Real host deletion and disk reclamation must be verified separately before production bootstrap.

## v0.2.1 physical acceptance (owner-approved scope, 2026-12-14)

Use an exact successful CI evidence package and separately authorized maintenance. Record PASS/PARTIAL/FAIL/NOT TESTED by platform. Verify disposable server schema transition and recovery before touching live storage. For Windows and Linux, preserve the existing enrollment, startup, appearance, Remote Ready where applicable and Auto Update preference; verify binary identity and absence of old executable backups, tray, reconnect and telemetry. For Standard Terminal, verify normal user identity only, correct platform heading, theme/resize, local authorization/visible Stop, browser close/disconnect, session cleanup, no concurrent desktop/terminal and deferred updates while busy. Check denied requests with local permission off. Confirm elevated options unavailable and helper routes absent; no elevated shell test or activation is required or authorized for this release. Verify server version, schema, health, auth, unchanged Compose/port/volume and updater state. Physical acceptance remains NOT TESTED until observed; approval of this scope does not authorize production deployment.

The v0.2.1 schema transition rehearsal is a real Docker exercise on the disposable hosted CI runner, using the immutable CI-177 schema-5 image and exact candidate image. It adds physical storage/CLI migration and backup-recovery evidence to unit tests but does not substitute for approved target-host maintenance or hardware acceptance. No production records or credentials enter the fixture.
