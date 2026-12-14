# OP-85: Remote terminal design (development only)

## Scope and current status

Windows and Linux are equal targets. Provide an interactive browser terminal
for an authorized operator on an enrolled device: Windows PowerShell via
ConPTY, Linux Bash via PTY, UTF-8 stream, ANSI rendering, resize and Ctrl+C.
No file manager, clipboard synchronization, remote desktop input, elevation,
system services, new listening ports, or persistent shell history on the server.
The shell runs with the existing ordinary agent user identity. Native shell
history/profile behavior belongs to the local OS; it is not managed by the relay.

The initial implementation is a standalone protocol package, not a route,
shell launcher or production capability. No terminal button activation,
database migration, Compose change or portal change in this phase.

## Authorization proposal (owner approval required before activation)

Terminal is more powerful than view-only desktop. Pairing and remote desktop
permission must not implicitly authorize shell access. Recommend a separate
persistent per-device local opt-in, default OFF, with a visible terminal-active
indicator and local Stop. An authenticated dashboard operator explicitly
requests each session. With opt-in ON no separate physical confirmation is
needed per session; OFF or opt-out immediately denies new sessions and closes
existing terminal sessions. Exact local authorization UX and lock-screen
behavior require owner approval before integration. Do not silently enable
terminal on an existing paired device. Existing desktop and updater behavior
remain unchanged except that a future update must defer while a terminal is
active or closing.

## Transport and trust

Use separate terminal capability negotiation, session purpose, role tickets,
HTTP endpoints and WebSocket subprotocol allmy.terminal.v1. No desktop ticket,
offer, relay frame or secret may be reused. Bind to authenticated operator
login, enrolled device and current connection generation. Exact HTTPS origin
and existing same-origin CSRF protections remain mandatory. Require both
role-bound single-use attachments and authenticated browser key confirmation
before shell launch. Trust the self-hosted server as in current media v3:
fresh 128-bit session secret delivered only over authenticated HTTPS to the
two peers. Encryption does not protect against a malicious server supplying
keys or browser code. No secret, input, output or command payload in logs,
URLs or persistent server storage.

Separate HKDF-SHA256 AES-256-GCM keys for each direction, salt UTF-8 canonical
43-character base64url session ID, info allmy.terminal.v1/<direction>/aes-256-gcm.
Direction is browser-to-agent or agent-to-browser. Separate HKDF proof key
info allmy.terminal.v1/<direction>/ready/hmac-sha256; HMAC message
allmy.terminal.v1/<direction>/ready/<session-id>. Fresh secret and ID every
session. Never resume or reset sequences with the same keys. First message in
each direction is encrypted 32-byte Ready proof, no other message before it.
Browser proof must be verified before starting the shell; the agent proof
confirms the agent direction before the viewer enables input.

Wire header 16 bytes: ASCII T, version 1, direction 1 or 2, kind, big-endian
uint64 sequence (starts at 1 and increases exactly by 1), uint32 plaintext
length. AAD is the complete header; nonce four zero bytes + big-endian sequence.
Ciphertext includes 16-byte GCM tag. One WebSocket binary message per packet.
Maximum payload 16 KiB, maximum packet 16416 bytes. Kinds:
1 Ready (32 bytes, both directions); 2 Input (1..16384, browser to agent);
3 Resize (two uint16 big-endian columns and rows, 1..500 and 1..250);
4 Output (1..16384, agent to browser); 5 Exit (uint32 exit status, agent to
browser, final). Input/output are raw terminal bytes, not JSON commands.
Reject bad headers, directions, lengths, GCM tags, replay, skipped sequences,
resize bounds and unexpected Ready. Any error ends the session.

## Lifecycle integration and next stages

Use bounded backpressure, cancellation-aware I/O and bounded memory. Never
drop terminal bytes as one might drop desktop frames; close on prolonged
backpressure. No unlimited queue or scrollback. Browser rendering must treat
shell output as untrusted, with no automatic clipboard writes, clickable
command execution or arbitrary HTML. Use a bundled, pinned terminal emulator.
A single exclusive remote interactive session per device is recommended for
the initial release. Agent quit, logout/revocation, control generation loss,
local Stop, browser close and transport failure must terminate the shell and
its attached process tree; no automatic session restoration. OS-specific
process cleanup and privilege checks must be tested, not assumed.

A. Independent terminal framing, encryption, validation and adversarial tests.
B. Linux PTY / Windows ConPTY adapters and process lifecycle tests; no routes.
C. Purpose-bound server/agent authorization, bounded duplex relay and synthetic
   integration. Confirm local permission policy with owner before enabling.
D. Browser terminal, cross-language crypto fixtures, local controls, update
   deferral integration and regression tests.
E. Final review, separately approved production enablement, signed release,
   real Windows/Linux automatic update acceptance (OP-84F) and terminal tests.

No dedicated empty release for OP-84F. Merge only the reviewed working terminal
release after CI and owner-approved capability policy. Reference installation
and deployment configuration are not changed by this development branch.

### Linux adapter initial implementation

Linux opens the exact PTY slave through TIOCGPTPEER, uses an ordinary-user
Bash session with a controlling terminal, and supports bounded resize,
interactive bytes and exit status. PID descriptors pin process identities;
cleanup targets only the dedicated session while its leader is unreaped.
Root execution is denied. Bash startup profiles are not loaded by this
initial adapter. Deliberately detached descendants or processes with changed
credentials are not a security containment guarantee; production lifecycle
acceptance must address and explicitly document that limitation. No remote
route or GUI calls the adapter yet. Windows ConPTY and integration remain
pending.

### Windows adapter initial implementation

ConPTY uses fixed Windows PowerShell from the OS system directory, no profile,
ordinary-user interactive session and no elevation. Create the shell suspended,
assign to a kill-on-close Job Object before resuming, and use separate pipe
read/write paths. Output is bounded to 16 chunks of 4096 bytes with a five-second
backpressure deadline. Cancellation drains/discards only shutdown output to
avoid older ConPTY close deadlocks. Normal exit drains output and reports the
shell status. The local test-only native adapter entry can exercise fixed benign
commands on an elevated CI runner; the exported production entry checks token
elevation and session ID. Native cleanup, blocked pipe cancellation, Ctrl+C,
child cleanup and interactive user behavior require CI and physical acceptance.
No network listener, Dashboard activation or production call site is added.

The Windows child startup explicitly sets STARTF_USESTDHANDLES with zero
standard handles and disabled handle inheritance. This prevents redirected
parent stdio from being duplicated into the ConPTY child (Microsoft Terminal
issue #11276 / discussion #15814). CI #181 showed a PowerShell prompt in the
runner log rather than the expected terminal output. The existing interactive
output assertion remains mandatory; no test is skipped to mask this failure.

### Isolated terminal hub and duplex relay

A separate terminal Hub owns its own instance of the reviewed session manager,
with role-bound single-use tickets, per-device admission and a four-pair
capacity including draining sessions. Desktop IDs, tickets and subprotocols
are rejected. The relay forwards browser Ready then agent Ready, with a
15-second handshake deadline, and preserves ordered ciphertext in both
directions without dropping bytes or keeping a queue. Each direction uses
one maximum-size packet buffer; writes and fragmented reads have five-second
deadlines and WebSocket ping checks liveness. Exit or any worker failure
cancels the pair, closes both sockets and releases capacity. Tests use local
synthetic WebSocket peers, not real shell execution. HTTP authentication,
current local capability/opt-in, cross-feature session exclusion, endpoint
shell execution and update deferral still require integration. No server route
is registered in this increment.

### Server integration (isolated only)

A separate terminal coordinator implements purpose-specific request, status,
approve, stop and authenticated attachment routes in the isolated TLS test
harness. Terminal control negotiation has separate terminal-only and combined
desktop/terminal subprotocols; legacy clients do not gain the terminal
capability. Device revocation, login replacement/logout and control loss
cancel terminal sessions. Admission checks reject simultaneous live desktop
and terminal records for a device. Full cross-feature draining exclusion must
still be enforced by the native agent. No production startup/config flag
constructs the coordinator yet. Agent opt-in, native execution and UI remain
pending.

Isolated TLS acceptance tests cover disabled routes, old-control denial,
operator cookie and Origin checks, purpose-specific offers and control keys,
exclusive live records, one-use viewer ticket delivery and cancellation on
login replacement. Native client and UI integration are not included yet.

### Shared agent integration

RunWithInteractive preserves existing RunWithMedia/telemetry callers. Only an
explicit terminal handler advertises the terminal control capability; desktop
and terminal offers share a single exclusive worker. TerminalRequest.Run is
single-use, checks local permission, obtains a purpose-bound ticket, attaches
using TLS and the terminal subprotocol, authenticates the browser Ready proof,
then starts a caller-supplied native PTY at 80x24. The GUI must supply a fixed
native starter and a concurrency-safe permission gate, cancel on local Stop,
and reconnect capability on opt-out. Input is bounded to eight pending packets;
permission withdrawal, backpressure or transport failure cancels and closes the
PTY before joining workers. Output/exit is encrypted; no command or payload
logging is added. No current GUI or CLI advertises terminal yet. Native UI,
preference handling, update deferral and production activation are still gated.

Shared endpoint tests exercise encrypted Ready, input, resize, output and exit,
wrong-secret rejection before shell start, and permission withdrawal during
blocked terminal input using a synthetic process. They do not replace native
process or integrated TLS acceptance. Close is invoked exactly once by the
endpoint; the adapter must make all blocked I/O interruptible.

### Native Windows GUI integration (development only)

Remote Terminal is a default-off, enrollment-scoped HKCU preference. A local
confirmation is required to enable it. Changing the preference reconnects the
control channel to renegotiate capability. Opt-out cancels an active terminal;
unpair clears the permission. The GUI establishes the red tray indicator and
Stop remote terminal action before approving an offer, and retains the
indicator and update exclusion through process cleanup. Initial conservative
policy requires the ordinary unlocked active console and a working tray;
headless/locked operation needs explicit policy review before production.
No production server startup enables the terminal coordinator yet. Linux GTK
integration and physical UX acceptance remain pending.

### Native Linux GTK integration (development only)

Linux has a separate enrollment-scoped default-off terminal preference, a
local enable confirmation, GTK notice and Stop button plus tray Stop. The
control channel reconnects on preference changes; unpair clears permission.
The native Bash adapter uses a pinned logind local unlocked graphical login
monitor (one-second check), independent of ScreenCast, PipeWire and restore
tokens. The indicator and update deferral remain until PTY cleanup. The
initial locked-session restriction, physical GTK/tray behavior and real
end-to-end lifecycle require acceptance before production enablement.

### Browser foundation and presentation (development only)

TerminalChrome uses the authenticated platform label: PowerShell · device name
or Linux Terminal (Bash) · device name. The existing resolved Dashboard theme
(Light, Dark, System) drives the shell palette and panel, without reconnecting.
Remote output cannot set this heading. TerminalCrypto implements the exact
Go wire protocol with independent directional WebCrypto keys, strict sequence
and authenticated Ready. TerminalSession provides bounded serialized input and
output, one-use attachment, no reconnect/storage/logging and local cleanup.
Independent Node crypto fixtures exercise both directions and adversarial
packets. The renderer and Dashboard button are not wired yet. An xterm.js
version and its style injection behavior under the existing strict CSP must
be verified before adding the locked dependency; do not relax global CSP or
use a CDN. Production enablement remains separate.

### Pinned emulator candidate and CSP acceptance

The xterm.js 5.5.0 and Fit 0.10.0 candidate is pinned to SHA-512 npm lockfile
values cross-checked against independent public project lockfiles. CI npm ci
must verify the downloaded bytes; direct registry access was unavailable in
this development environment. Upstream issue #4445 identifies dynamically
injected style elements as incompatible with strict CSP. A build plugin targets
only the two reviewed DOM-renderer creation sites and substitutes constructed
CSSStyleSheet objects, failing if the package shape differs. No global DOM
interception, external CDN or unsafe-inline is introduced. Local Chromium/WebKit
fixtures test actual CSP, output, keyboard, resize, theme and stylesheet disposal.
This candidate is not imported into the production Dashboard bundle yet.
Integrate only after the browser gate passes. OSC title, hyperlink and clipboard
handlers are blocked by the adapter. Security and compatibility acceptance remain
required before release.

### Dashboard terminal integration

Dashboard has one exclusive interactive selection (Desktop or Terminal). The
Terminal button requires an online native platform advertising terminal capability.
A full-width responsive terminal panel displays the authenticated platform and
name; the existing Light/Dark/System theme updates the active emulator without
changing session identity. Stop, component disposal, capability loss and hidden
page close the browser session and dispose volatile rendering state. The pinned
emulator and its CSS are bundled locally through the reviewed CSP build plugin;
only the existing trusted terminal WebSocket boundary may extend connect-src.
The real dashboard bundle is tested against synthetic encrypted WSS peers in
Chromium and WebKit, including both platform labels, live theme, typed input,
resize, exclusivity and cleanup. Actual native end-to-end and production
activation remain separate acceptance gates.

### Lifecycle and update admission review

Both native UI update paths share a fail-closed admission predicate for
shutdown, capability reconnect, transition, desktop and terminal activity.
Windows counts pending offers and active indicators independently; Linux
retains the session marker until the terminal-ended event after native
cleanup. Windows cancels an offer if the local tray Stop affordance cannot
be updated and bounds UI offer delivery to 45 seconds. Tests cover all
admission states and the Windows pending/active/draining/reconnect sequence.
Native tests observe a harmless shell child through its exact process
handle/pidfd after Stop. These tests do not claim Linux containment of
processes that deliberately escape the private session or change credentials.
Blocked native I/O, physical tray behavior, lock policy and unattended update
installation remain acceptance gates; no production configuration is changed.

### Final security review: admission and trusted proxy

Desktop and terminal coordinators now use the opposing hub's BusyDevice
predicate under the registry lock. A cancelled record may disappear before
socket workers exit; the hub retains exclusion through that draining interval.
This is server-side socket lifetime exclusion, not proof of native process
cleanup. Native agents still serialize handlers through their exclusive worker.
Independent trusted-proxy tests cover explicit enablement, exact Host and
Origin, single forwarded HTTPS protocol, trusted peer address, cookie and
ignored external identity headers. Production enablement is still disabled.

### Release readiness: disabled-by-default startup gate and integrated TLS test

`ALLMY_TERMINAL_ENABLED` is an independent boolean server startup gate, default
false, requiring the same explicit public HTTPS origin and trusted reverse
proxy boundary as media. It is not set in Compose, deployment, or production.
A real agent control connection now participates in an integrated TLS fixture:
server request, heartbeat offer, agent approval and role-bound attachments,
mutual encrypted Ready, input/output and resize, device revocation and worker
cleanup. The PTY in this fixture is a deterministic pipe substitute. Native
PTY adapters have separate OS-specific tests; physical device, production
proxy, unattended update and lock-policy acceptance are not implied.

## OP-85G: Owner-approved extended scope (13 December 2026)

This section supersedes the earlier proposed ordinary-user-only and
unlocked-only policy. Development remains disabled by default on the server.
The owner approved separate standard and elevated terminal modes for personal
device administration. An active logged-in local console may be locked;
monitor power, HDMI and ScreenCast permission are not terminal gates. Logout,
inactive or ambiguous login, local Stop, opt-out, unpair, and control loss
still deny or end terminal access. Desktop capture keeps its existing stricter
login and lock checks. Physical validation remains pending.

### Elevated terminal implementation contract (not yet implemented)

- Keep the ordinary GUI and network-facing agent unelevated. Separate
  enrollment-scoped Elevated Terminal opt-in, default OFF, subordinate to
  Remote Terminal. Explicit one-time local Administrator/root authorization.
  A normal-user setting alone must never confer elevated access.
- The elevated mode is an explicitly selected capability and session purpose.
  Bind the selected mode to request, offer, approval, role tickets and proof;
  unknown or inconsistent modes fail closed. A legacy agent must never be
  presented as elevated. No silent fallback from elevated to standard or
  vice versa. Trusted UI heading states the actual mode.
- Use a dedicated, protected native helper, not the existing user-writable
  agent binary with administrator execution. Windows helper identity must be
  the authorized administrator, not an implicit SYSTEM shell. Linux helper
  must be separate from the existing credential and update brokers. No new
  network listener, credential storage or arbitrary executable/path/argument
  selection. Only the fixed PowerShell or Bash adapter for an authorized
  session. Helper IPC authentication, ownership, local opt-out, session
  authorization, cleanup and signed update compatibility are release gates.
- A same-user agent IPC caller is not automatically trusted with root or
  Administrator authority: explicitly assess same-user compromise and the
  local privilege boundary before choosing the final helper authorization
  design. Do not reuse the normal user's writable opt-in as a privileged
  authorization record. No blanket passwordless sudo or user-writable
  elevated task executable.
- Preserve local indicator/Stop, mutually exclusive interactive workers and
  updater exclusion until native cleanup. No persistent command/output log.
  No new production deployment configuration until separately approved.
- Tests: wrong mode/ticket/proof, stale enrollment, local authorization OFF,
  helper integrity/IPC, unauthorized local caller, lock vs logout, process
  cleanup, update deferral, Windows and Linux real-device acceptance.

The first combined increment changes only the ordinary-user terminal login
gate, adds native shutdown pressure regression tests and makes CI test names
visible. Elevated helper, privileged authorization, mode negotiation and UI
are not implemented by this increment.

### Local elevated adapter increment (not network enabled)

The standard-only network path rejects elevated and unknown modes before
allocating a session and rejects non-standard offers. No elevated capability
is advertised. Local adapters require an already privileged process: real
and effective UID/GID zero on Ubuntu, with /root and a sanitized environment;
or an elevated interactive Windows user token, not session zero or built-in
service identities, with a fixed system-directory working directory.
The ordinary-user adapters retain their privilege gates. Windows inherits
the calling process environment; a future protected helper must establish
a safe environment and verify the authorized administrator identity.

The new native entry points are only exercised by local tests, not called
by network or GUI handlers. No task, service, IPC endpoint or elevation
mechanism is introduced. Full mode-bound negotiation/proof, independent
privileged consent, protected helper installation/updates, cleanup and
physical acceptance remain mandatory before activation.

### Mode-bound cryptography and privileged trust boundary

Standard mode preserves the deployed v1 cryptographic transcript. Elevated
mode adds the literal /elevated after allmy.terminal.v1 in every directional
HKDF and Ready HMAC context. Both Go and browser independently reject invalid
explicit modes. The shared endpoint has a mode-aware internal primitive;
the existing network-facing agent still calls the standard-only entry.
Tests use synthetic processes to prove that standard Ready cannot start an
elevated endpoint and that matching proof and permission withdrawal preserve
cleanup. This does not yet authorize privileged remote access.

Important: mode-separated keys are not a local privilege boundary. The
ordinary agent must not receive the elevated session secret, privileged
credentials, or a local RPC that directly accepts arbitrary shell input.
The proposed helper must authenticate the server and its own separately
authorized enrollment independently, with OS-protected configuration and
credential storage. A minimal outbound HTTPS/WSS helper is preferable to
trusting user-writable IPC messages; it would use the existing server origin
and no additional listening port. The server must bind privileged admission
to the same device, operator login and a separate helper generation; it must
not deliver elevated offers or secrets on the standard agent connection.
The normal GUI may present state and request local Stop, but cannot authorize
an elevated session by itself. Enrollment, helper transport, OS-protected
installation, update contract and revocation must be implemented and tested
before enabling the elevated mode. No privileged transport or service is
registered in this increment.

### Isolated privileged helper enrollment transport

The prototype exercises separate one-use operator-issued helper grants and
helper credentials over actual loopback TLS. Grant and credential prefixes
are intentionally incompatible with ordinary agent tokens. The grant binds
the existing non-revoked native device, platform, issuing operator login,
and expiry. The helper exchanges it without browser cookies, receives its
own credential, and verifies that identity independently. Revoke and
device revocation reject subsequent authentication. No elevated offers,
keys, terminal launch, local IPC or production route is available.

This prototype uses bounded volatile hashed credentials and pending grants
only. The normal Handler never registers these routes, even with terminal
enabled. A durable credential table would require a reviewed schema change
from 5, explicit offline migration and updater compatibility; it is not
performed here. The existing signed agent manifest also has an exact binary
set, so privileged helper installation and upgrade require a versioned
publication/installer contract. Local administrator consent and OS-protected
credential storage must precede enabling this transport; possession of a
grant is not proof of an elevated process. Separate helper control
generation, session admission and the native endpoint remain to implement.

### Persistent helper credential prototype

The isolated fixture now explicitly creates the proposed helper credential
table and persists only credential hashes, with a unique device binding
and foreign-key deletion. Tests exercise restart persistence, explicit
revocation and deletion. Grant state remains bounded and volatile; no
production route or schema migration is registered. Schema 5 is unchanged
outside the fixture. The eventual durable migration and signed helper
distribution must be coordinated with the stable version transition.
Linux helper credential storage must also address OP-86's firmware/TPM
recovery requirements; no silent change to the current PCR policy.

### Isolated helper control and session admission

The loopback TLS fixture now registers a dedicated helper WSS control
protocol. It has a separate credential and generation in the same terminal
coordinator, never populates ordinary device telemetry, and delivers elevated
offers only to the authenticated helper. The existing terminal hub provides
shared capacity and excludes concurrent standard/elevated requests. A live
standard device is also required. The elevated grant explicitly identifies
its mode. The helper credential and generation are rechecked at approval,
attachment and coordinator sweep; helper revocation cancels the generation
and its terminal pair. Ordinary agent credentials cannot approve elevated
sessions even if given the connection key. No production route is registered.

This increment tests actual TLS helper control and authorization using
synthetic peers. It does not install a helper or expose a native elevated
shell. Separate OS-protected consent/credential storage, helper-side
execution, native cleanup acknowledgement across distinct processes,
signed distribution, dashboard UI and physical tests remain mandatory.
The schema 6 migration and v0.2.1 publication transition remain unperformed.

### Isolated helper runtime end-to-end

The helper client can now establish its independent TLS control connection,
receive only elevated offers, validate an explicitly elevated approval,
attach using its own credential, and run the mode-bound endpoint with a
synthetic terminal process. It fails closed on non-loopback origins, denied
local permission, control failure, overlapping offers and invalid modes;
one worker is joined on cancellation. A synthetic TLS integration test
exercises proof-before-start, resize, encrypted echo and helper-only
revocation/cleanup. Elevated records also pin the original standard agent
connection, not merely its device ID, so reconnect cannot inherit a session.

This is deliberately an isolated integration primitive, not a privileged
installation or production execution path. Native process containment,
protected credential storage and consent, cross-process cleanup
acknowledgement, updater coordination, production route admission and
v0.2.1 release migration remain open. No machine configuration or TPM
policy is changed.

### Native helper prerequisites: identity and protected credential loading

The Windows elevated local adapter now requires an enabled Administrators
group, rejects deny-only group membership and restricted tokens, and
creates its child with a fresh Unicode environment derived from the
system directory rather than inheriting the parent's PATH, module path or
environment secrets. Standard ConPTY behavior is unchanged. This is not
yet proof of the enrolled interactive account or a protected installation.

Linux has a deliberately unwired reader for an encrypted systemd credential
unsealed into the fixed terminal-helper service credential directory.
It requires real/effective root UID/GID, root-owned non-writable parent
directories, a private credential directory, an exact 0400 regular file
with one link, bounded strict JSON, and matching expected origin/device.
It does not accept a user-supplied path or CREDENTIALS_DIRECTORY override,
reuse the normal user's broker, create a plaintext fallback, provision a
TPM credential or install/start a service. Root and non-root tests check
the protected read boundary using synthetic data.

The actual systemd credential directory permissions must be verified on
the supported platforms before activation. The TPM policy and recovery
contract remain subject to OP-86; no PCR policy change is made. Windows
protected credential storage, executable/ACL verification, local
enrollment consent and active-console identity, native containment and
signed installer/update integration remain required before enabling a
real privileged helper.

### Windows protected helper credential prerequisite

The candidate credential reader uses a fixed 64-bit HKLM key, never
HKCU. It requires an already elevated interactive administrator whose SID
matches the provisioned identity. The actual open key must have a protected
DACL with exactly SYSTEM and Administrators full access and a trusted
owner. Other ACEs, inherited/unprotected or null DACLs and user ownership
fail closed. A bounded binary DPAPI payload is bound to origin, device and
user SID; plaintext, incorrect bindings and tampering are rejected.

Current-user DPAPI is not isolation from the ordinary process of that same
user if the encrypted blob leaks. The restrictive ACL is indispensable.
CI exercises synthetic security descriptors and real DPAPI encryption and
decryption without creating a machine registry key. The actual key creation
and effective ordinary-user denial require separately verified installer
provisioning and physical acceptance. No installer, task, service, elevation
prompt, production transport, registry write or TPM change is performed by
this increment. Executable path and directory ACLs, active-console SID,
native cleanup and signed distribution remain activation gates.

### Separate signed privileged-helper payload contract

The ordinary agent update package and its exact binary set remain unchanged.
A separate helper manifest is signed with the pinned release trust key and
uses the distinct allmy.remote.terminal-helper.v1 purpose. It contains
exact stable version, revision, server sequence and exactly two platform
binary descriptors. The privileged installer must supply the independently
verified expected release identity; ordinary package manifests and helper
manifests are not interchangeable. The offline assembly script verifies
exact input files, BUILD-INFO, sequence and checksums before signing.
Tests use synthetic inert inputs and ephemeral signing keys.

Linux executable preflight verifies the fixed /usr/local/libexec helper
through root-owned, non-writable, non-symlink parent directories and the
same open regular file with root ownership, one hard link, exact 0700
mode and signed size/hash. This preflight does not install or execute a
binary. Windows executable ACL/path verification and both platform
provisioning and update commit boundaries are still required. No helper
artifact is included in the public release or installed by this increment;
production runtime, service/task registration and local consent remain
disabled pending completion and acceptance.

### Native preflight executable and actual CI binary set

Both platform jobs build a separate allmy-terminal-helper executable with
the canonical release version, exact revision and server sequence. The
ordinary agent ZIP and installer remain unchanged. The helper artifact
set is independently checked by the cross-platform CI job using an
ephemeral test signing key, never the release private key. No public
helper release or installation is authorized by this test.

The executable currently implements only --version and a read-only
--verify-installation command that accepts bounded signed metadata on
stdin and checks the pinned release key, link-time identity and protected
fixed installed executable. All other invocations fail closed. Windows
preflight requires an already elevated interactive administrator, a
fixed local Program Files location, no reparse points, explicit protected
SYSTEM/Administrators-only ACLs on the helper directory and file, one
hard link, and hash/size verification on the same open handle. The
privileged installer must still establish and maintain the trusted parent
directory and task boundary; preflight alone is not permission to launch.
Linux retains its root-only fixed path preflight. Native installation,
consent, local login/session monitoring, cleanup acknowledgement and
production activation are still open. No task, service, registry state
or machine configuration is changed.

### Native first-install commit primitive

The already trusted local privileged installer can independently verify a
helper manifest with the embedded release key and bounded exact payload
before entering the filesystem commit. Linux stages in the held root-owned
fixed directory and uses a non-replacing atomic rename. Windows creates
the fixed protected directory with an explicit SYSTEM/Administrators
descriptor, checks ancestor owner and ACL mutation rights, rejects reparse
points, and stages with an explicit protected descriptor and a
non-replacing write-through move. Identical retries reverify the existing
file; a different existing executable, unsafe directory or untrusted
signature fails closed. No old file or backup is made. Synthetic tests
exercise actual first-install filesystem writes only in temporary fixture
directories, never in a real machine installation. The Windows parent ACL
policy is intentionally conservative; compatibility with the user's real
Program Files/volume ACLs must be physically verified, not bypassed.

This primitive does not self-elevate, accept arbitrary target paths,
install services/tasks, register consent, or enable remote connections.
It has no ordinary-agent caller. Existing different helper versions
require the later reviewed protected update commit boundary. No machine
provisioning is authorized until the caller, native login binding, consent
and lifecycle contracts are complete.

### Protected local consent and active-login preflight

The helper reads an explicit versioned opt-in bound to origin, device
and OS principal, separately from the ordinary user's terminal
preference. Linux requires a fixed root-owned 0600 regular consent
file, protected path and no links. Windows requires a binary consent
record under the protected helper HKLM key and existing ACL validation.
Missing, malformed or disabled records fail closed. The authorization
snapshot includes the separate native credential and a pinned active
physical session. Its recheck rejects consent, credential or session
replacement. Linux queries fixed system logind properties through
/usr/bin/loginctl with a bounded timeout and clean environment; only an
active local seat0 user graphical session for the exact UID qualifies.
Windows checks the active console session and elevated token SID,
then resolves the console's actual WTS user/domain to that same SID.
An alternate administrator token must not substitute for the logged-in
account. Locked local sessions remain eligible under the existing policy.

The helper executable offers a read-only --verify-local-consent preflight
after the signed installation proof. It does not create consent, write
credentials, connect to the server, launch a shell or register a task.
Live login checks, real platform provisioning and Stop/ordinary consent
revocation integration require physical acceptance. The isolated relay's
elevated agent authorization also now uses the pinned standard connection
record, rather than accepting any replacement ordinary connection.

### Privileged first-provisioning and local permission withdrawal

ProvisionNativeHelper is an unwired trusted local installer primitive.
After explicit local elevated consent and separate enrollment, it checks
the active principal/session and refuses an existing installation record.
Linux uses fixed systemd-creds host+tpm2 encryption with PCR 7 and the
helper-state credential name, verifies decryption in memory, and commits
the separate 0400 encrypted blob before the root-only consent file. No
plaintext persistent credential, host-only fallback or ordinary broker
change is made. Linux file publication is non-replacing and serialized
with a protected directory lock. Interrupted provisioning can leave an
encrypted blob without consent; recovery must be explicit.

Windows encodes and roundtrips the separate DPAPI state, creates a new
HKLM key with a protected descriptor at creation, verifies that ACL,
and writes/flushed the protected state before consent. No existing key
is overwritten. The final binding is rechecked before permission commit.
Local revoke removes only consent, retaining the separately protected
credential; this is not server credential revocation or proof of native
process cleanup. The caller/UI, service/task, real TPM/registry provisioning
and runtime activation are not wired by this change. The new helper's
TPM sealing candidate requires physical verification; OP-86 remains
separate and the existing broker's policy is unchanged. Re-enabling
after revocation and recovery of interrupted provisioning still need
an explicitly reviewed transaction.

### Native isolated lifecycle integration

The actual Windows Administrator and Linux root PTY adapters are now
connected to a separate native isolated runtime entry with the protected
local authorization snapshot. Public origins are still rejected. There is
no executable/service invocation of this entry. The trusted local launcher
must supply a concurrent-safe availability predicate covering standard
consent and a live local GUI, plus a synchronous active-indicator/Stop
hook before any process starts. The native Close result is reported exactly
once; a failed cleanup is never reported as success. Linux's same-session
PTY cleanup does not guarantee containment of deliberately detached root
descendants, so this callback is not proof of complete OS containment.

Slow protected credential and active-login checks run in one sampler at
500ms intervals rather than per packet. Data-path checks use a snapshot
with a maximum age of four seconds; denial or staleness latches for the
runtime and cancels it. Local GUI Stop/withdrawal is checked independently
by the existing 250ms permission watchers and before data I/O. Native
shell closure precedes sampler join; an in-flight Windows OS account
query can delay final sampler return and must be physically verified.
No native runtime activation, new background service or publication is
authorized. Tests cover gate staleness/withdrawal, indicator-before-start,
cleanup result propagation and missing permissions. Real local UI IPC,
privileged service/task provisioning, root containment, re-enablement and
production proxy/schema integration remain gates.

### Local GUI reservation and cleanup contract

The common native helper local control coordinator is default-off and
requires a generation-specific GUI indicator acknowledgment before
launch. Stop, disconnect and transport loss withdraw availability;
a draining reservation remains busy until native cleanup completes.
Unconfirmed loss or failed cleanup remains failed/busy until the
trusted launcher independently confirms termination for that exact
generation. Stale acknowledgments and overlapping reservations are
rejected. The coordinator is in-memory only and has no OS IPC listener,
service/task registration or ordinary GUI caller yet. Its Busy predicate
is intended for the existing desktop/terminal mutual exclusion and
Auto Update idle gate; the actual UI-thread wiring and authenticated
IPC boundary remain required. No new persistence or restart policy
is introduced.

### Bounded local IPC protocol and native peer checks

The private fixed-size local protocol carries only availability, indicator
acknowledgment, Stop and correlated reservation status. It accepts no
terminal input, arbitrary path, credential or executable. Every request
must advance its connection sequence exactly once; invalid messages,
deadline expiration and transport loss withdraw the local lease. Stop
cannot be reversed on that connection. Unconfirmed cleanup keeps its
generation even if a subsequent local Close succeeds, allowing explicit
trusted termination recovery.

Linux checks actual Unix socket SO_PEERCRED and returns a live pidfd for
the expected local peer. The launcher still needs to establish and pin
the intended process identity (including executable and PID lifetime);
opening a pidfd after SO_PEERCRED alone is not sufficient against PID
reuse. Windows checks named-pipe peer PID against a launcher-held process
handle, session, SID, token elevation and liveness. Protected endpoint
creation/ACLs and executable binding remain prerequisites. Windows tests
exercise invalid handles; a real named-pipe positive identity test is
still required. The stream tests use in-memory pipes, not a production
listener. Neither platform has a registered native IPC endpoint, UI
thread integration, or active service/task from this increment.

### Local GUI IPC integration boundary

The native GUI now consumes a trusted-launcher-supplied authenticated stream via the bounded IPC client. Its UI-thread bridge reserves the slot before ACK, uses the native terminal indicator and Stop path, and holds a known generation on transport loss. Windows capture admission also rejects a locally active standard terminal. Both update gates reject an attached helper until it has withdrawn and the GUI has observed idle. The Windows attach method and GTK attach event are internal integration points, not an activated launcher. No endpoint discovery, task/service registration, credential transfer, elevated runtime entry point, or public capability is enabled by this change. The trusted OS launcher, protected endpoints, idle-update quiescence/rearm, failure recovery and physical acceptance remain required.

### Native endpoint boundary

The Linux endpoint now binds a real one-shot Unix socket in a newly created launcher-owned directory, with only the enrolled UID permitted by the socket mode. It pins the independently selected GUI process before accept, checks kernel peer UID/PID and the protected installed GUI inode, and monitors process lifetime/image while IPC is armed. A stale directory is refused, not automatically deleted. The fixture exercises the complete Poll/ACK/Stop/drain exchange over the actual socket. Root-side executable identity and the trusted launch path remain mandatory; same-UID process integrity is not guaranteed by these checks. On Windows the elevated endpoint creates a fixed local first-instance named pipe with an explicit protected ACL and no remote clients. A real pipe test covers both kernel peer PID directions and collision refusal, independently of interactive-session checks. The Windows bounded overlapped stream adapter, protected launcher and OS peer/image binding remain open. No service/task, public runtime entry, or feature capability is enabled here.

### Windows connected pipe transport

The connected Windows endpoint now uses overlapped ConnectNamedPipe with a bounded accept and completion-aware cancellation, followed by the Go pollable file adapter. A handle without deadline support is rejected. The fixed client uses the enrolled SID's explicit data access mask and identification-only SQOS; both sides require the expected pinned process and active console identity before any IPC messages. The server monitors the pinned process and console session while serving the existing local reservation protocol. Actual named-pipe tests exercise Poll/ACK/Stop/drain, read deadlines, close and accept cancellation. The trusted launcher must still establish signed installed image identity, protected consent and endpoint ownership before transferring handles. No task/service or elevated runtime entry is registered or activated by this transport.

### Bound isolated helper lifecycle

The native Unix endpoint and Windows pipe transport are now composed with protected local authorization and the native helper runtime in one owned lifecycle. The runtime waits for authenticated UI availability; IPC loss cancels and joins it. A remote runtime shutdown permanently retires the coordinator, with an explicit final retired/idle observation on the IPC stream. The client cannot rearm a retired connection; missing cleanup remains busy. The local transport has a bounded post-shutdown drain window so it can report cleanup even on parent cancellation. Tests exercise authenticated-stream readiness, ACK-before-start, runtime-driven retirement and final idle. These native compositions still have no registered launcher, CLI activation, protected enrollment caller or public-origin capability. The independently verified installed executable/process selection and native containment remain prerequisites. Windows ordinary GUI identity in a user-writable directory is not a privileged trust anchor.

### Dashboard terminal mode selection

The Dashboard now offers explicit native shell choices without inferring elevated permission from standard terminal support. A missing or false elevated_terminal_available flag disables the elevated option; no production server advertises it in this change. The selected mode is fixed for the session and bound to its cryptographic context. An elevated request must receive an explicit matching response; no downgrade to standard is permitted. Legacy standard request and response shapes remain compatible. The browser uses the existing resolved theme, Stop and single interactive slot. Browser fixtures exercise mode selection and rejection of a mismatched response; they do not establish native elevated acceptance. Production helper routes and credential schema remain unchanged.

### Schema 6 and isolated capability integration

Schema 6 adds only the empty separate helper credential hash table. Existing schema-5 databases require the explicit offline migration; ordinary startup refuses to mutate them. Native helper enrollment remains isolated-only. The authenticated device list advertises elevated availability only in the isolated coordinator with a live standard terminal generation and independently authenticated live helper bound to that same standard connection. Disconnect, revocation or credential mismatch withdraws availability. No production helper routes are registered. The stable candidate has schema-6 image/runtime identity, but the existing schema-5 automatic publication guard and deployed updater remain unchanged. The schema transition and coordinated stable release must be separately reviewed before publication.

### Privileged isolated enrollment entry

The signed helper entry can now consume a bounded enrollment request on stdin, containing the signed installation proof, exact expected origin/device, one-use grant, native principal and explicit consent marker. The already privileged local caller remains responsible for obtaining actual owner consent; the marker alone is not proof of a local UI interaction. The helper verifies installation, isolated HTTPS origin, protected store availability and the active physical login before enrollment. The server checks the expected device before consuming the grant. A successful response is verified and committed through the native protected provisioning primitive bound to the same login. Interrupted provisioning requires explicit operator recovery; no overwrite, fallback, automatic revoke or credential output. A separately authenticated local invocation may withdraw protected consent without claiming native cleanup. No public-origin enrollment, shell activation, task/service registration or ordinary GUI launcher is enabled by this change.

### Native lifecycle visibility and local withdrawal

Both native GUIs now expose the observed elevated helper lifecycle (unavailable, local link attached, pending, active, stopping, cleanup unconfirmed) and a separate Stop helper action when an authenticated local stream is attached. This is deliberately not an enable switch or a durable authorization assertion. The Stop action withdraws the runtime lease only; protected consent revocation remains a privileged operation. The ordinary GUI cannot independently establish trusted launcher identity. The release smoke contract additionally verifies that standard terminal and helper routes are absent with default feature settings. Production activation remains blocked.

### Running helper image binding

The privileged helper entry now verifies signed installed file identity and checks the executing process before installation preflight, isolated enrollment, local authorization verification or consent withdrawal. On Linux the protected open file must match the kernel /proc/self/exe device/inode and remain single-linked. On Windows the kernel-reported current process path must match the protected installation and both open handles must have matching volume/file IDs, single links and sizes. The protected handles remain open during the local action; Windows denies write/delete sharing. Installation-only checks remain separate. These checks do not prove in-memory process integrity, establish an independently trusted GUI, authorize elevation, or launch a shell. Windows kernel path/file ID verification is not a kernel measurement of loaded image bytes. Actual installed-process positive acceptance, owner consent, launcher and runtime activation are still separate gates. The loopback-only boundary and publication guard remain unchanged.
