# Stable release naming transition (owner decision 2026-12-13)

Public server and agent releases will share a normal 0.2.x version,
starting with v0.2.1, then v0.2.2, v0.2.3 and so on. The public version
must not include a CI run number, attempt or preview suffix. A released
version is immutable; never move a tag or reuse a published version for
different bytes. CI run sequence, attempt, exact revision and immutable
digest remain independent internal provenance/compatibility metadata.
Failed CI does not consume a public release number.

## Compatibility inventory and transition gates

- The existing deployed agent understands only 0.2.0-preview.N.A, and
  discovers only GitHub prereleases. Its signed manifest checks exact
  platform/binary sets. It cannot discover a stable-only new release.
- The current server host updater checks the old version text against
  its monotonic sequence, validates registry tags and stores version,
  revision and sequence in its durable journal and rejection ledger.
  A simple rename would stop safe automatic updates.
- Keep the independent server compatibility sequence monotonic, even
  when the public version restarts at patch 1. Stable 0.2.x succeeds all
  0.2.0 preview versions. Reject a return to preview and any equal/older
  patch. Retain exact signed identity, checksum, revision and server
  compatibility checks. Stable release metadata must not bypass signing.
- Implement stable readers first, then update the CI version source,
  publication scripts, server updater, installer and package validation
  together. A new privileged helper requires a versioned signed binary-set
  contract. Current compose, port, volume, and credentials stay intact.
- Old installed readers need an explicitly approved verified one-time
  migration/bootstrap or another reviewed compatibility transition before
  the first stable release. No further preview-named public release.
  Do not publish an incompatible artifact or silently repurpose a tag.
- Verify both platform updates, server host transaction/recovery, preserved
  rejection ledger and digest/sequence checks, and no agent binary backup.
  Production deployment remains a separate approval.

Initial development: new agent readers recognize canonical stable 0.2.x,
keep legacy ordering, discover matching stable GitHub releases, and accept
a canonical stable server version with a separate positive sequence.
Tests cover signature and category checks, old/new ordering and legacy
compatibility. Publication, server updater and installed-reader migration
are not yet changed. No release is authorized until these gates pass.

## Host and publication compatibility implementation

The host updater now validates stable public versions independently of
the monotonic CI sequence, and requires both to advance. Its state and
journal fields, schema-5 guard, digest verification, rejected sequence
high-water mark and server rollback behavior remain unchanged. Regression
tests cover the legacy-to-stable update, replay of equal/older public
versions with higher CI sequences, and rollback of a failed first stable
candidate. The existing internal registry discovery alias stays unchanged
for this transition; it is not a public version number.

The Linux installer now recognizes both version formats and orders stable
versions above legacy versions. Signed agent assembly and release category
validation accept stable versions with a separate server compatibility
sequence. The image publication guard accepts both identity formats and
rejects public version regression. These are code/test changes only:
the workflow still constructs legacy build identities until the explicit
release version source and mixed-attempt metadata checks are wired.
No new public version has been published. Installed readers still require
a reviewed transition; this is not permission to modify live devices.
The binary-set schema is unchanged; a protected helper must be separately
verified and included in the reviewed installation/update contract.

## Canonical build version and CI artifact isolation

The root VERSION file is the public version source (currently 0.2.1).
All release builds, image/runtime identity verification, agent-set
verification, Linux installer assembly and signed publication read that
same checked-out source. Change VERSION once per intended public release;
failed CI does not advance it. The dashboard accepts both old preview
identities and canonical stable versions.

The workflow downloads artifacts from the exact run ID and the current
run attempt only. Every server, Windows, Linux, release-set and installer
artifact has an attempt-qualified internal name. A partial rerun cannot
silently combine an old successful binary with a new attempt. If a
required artifact is missing, rerun all jobs. This does not change public
version numbering or the existing internal registry discovery alias.

No production publication or installed-reader migration has been performed.
The branch remains draft. Before merging, verify the stable build pipeline,
complete the approved standard-terminal release gates, and obtain
approval for the one-time installed-reader transition. Per the owner
decision on 2026-12-14, the independent elevated launcher and activation
are deferred; no elevated capability may be enabled in v0.2.1.

## Schema-6 candidate gate

The stable development candidate now expects schema 6 (empty separate helper credential hash table); the schema-5 deployment has not changed. Normal startup refuses older schemas. The existing automatic publisher deliberately rejects schema-6 candidates, and the agent publisher depends on its success. This is a release blocker, not an authorization to disable publication checks. The reviewed transition must cover the explicit offline database migration, verified recovery backup, host updater compatibility and installed-agent stable-reader transition before any discovery or signed release publication. Historical preview identity checks remain schema 5.

The schema-6 host updater candidate now refuses any legacy schema-5 current/previous release or cross-schema recovery journal before a transaction. Future stable-to-stable updates retain the same-schema rollback contract. Historical pending cleanup records remain available for explicit maintenance review. No production state, updater, image or database has been changed by this implementation. The first stable cutover and immutable release publication remain separate approval gates.

### Initialized Linux reader transition

The installer now has a dedicated first-stable transition for the already updater-enabled preview installation. Unlike legacy bootstrap it permits an existing empty update root, requires stopped update units and the normal desktop and installation locks, verifies every recorded installed shared file, retains unchanged service units, and replaces only the exact three binary paths with a forward-only installation record. It rejects pending automatic updates, unknown content, downgrade, reuse with a different bundle and stable-to-stable manual reuse. The operator must independently verify the exact accepted CI bundle checksum/provenance before root execution; no production action or public release is authorized. Windows still needs its separate verified ordinary-user transition. No credentials, enrollment, portal, preferences or binary backups are changed by the implementation.

The Windows first-stable maintenance entry now uses the existing normal-user installation lock and verified forward-only pair replacement. Independently accepted exact old and new SHA-256 identities must be supplied by the local operator; the staged v0.2.1 CLI must itself be verified before execution. The ordinary account, readable enrollment, fixed pair paths and empty update root are checked, and no preference or credential change, elevation, auto-launch or backup is performed. The Linux and Windows maintenance implementations remain uninstalled; the first release publication and actual host/agent cutover are still separate gates.

## Exact CI review evidence (not a publication)

Draft PR CI now exports the already smoke-tested, disposable server image alongside the existing platform binaries and installer. The existing cross-platform gate consumes all exact run/attempt artifacts after successful core, platform and installer jobs. It produces a separate read-only review evidence JSON binding the tested checkout (PR merge revision and PR head distinguished), run/attempt, schema/version/sequence, server tar SHA-256 and classic config ID, Windows/Linux binary identities, complete installer checksum manifest and separate helper identities. The installer must contain the exact same Linux binaries and build metadata and the tested installer script. This is CI integrity evidence, not an independent signature or attestation, physical acceptance, or publication approval. The production helper signing and schema-5 automatic publication guard remain unchanged. No registry alias, GitHub release or installed host is modified. Use only a successful exact run/attempt and independently verified artifact provenance for any later approved maintenance operation.

## Public transport boundary

The existing release policy is unchanged: helper enrollment and elevated runtime remain isolated-only. Proxied terminal coordinators explicitly reject helper registration, elevated admission and elevated record/agent authorization, in addition to the capability-advertisement restriction. Regression coverage verifies the absence of helper routes on the public-style handler and explicit elevated-mode denial even with an authenticated operator and trusted proxy headers. These tests do not activate terminal features on any installed host. The remaining first-stable cutover, physical acceptance and independent trusted launcher are not approved by a successful CI result.

## Owner-approved v0.2.1 scope (2026-12-14)

The first stable candidate proceeds with the existing Dashboard, normal-user Standard Terminal and Windows/Linux agent updates. Elevated Terminal activation, its real switch, protected launcher and physical elevated acceptance are deferred to a separate development block. Existing isolated-only research and regression coverage remain; no production helper registration, installation, signing, activation or consent change is in scope. Schema 6 remains the reviewed candidate schema (empty helper credential table alone does not grant authority). This scope approval is not merge, publication, deployment or device-maintenance approval.

The schema-6 updater now recognizes the already implemented explicit standard-terminal server flag in the fingerprinted Compose contract, requiring the same trusted proxy and HTTPS boundary as media. Both flags remain independent and default disabled. Direct host-loopback probes require 403 for opted-in standard terminal routes, 404 for absent routes, and 404 for every helper route in all profiles. No example Compose setting is enabled. Any actual change to the pinned production environment requires separate approval.

Remaining release gates: exact successful CI, reviewed disposable schema-5 to schema-6 migration and server recovery rehearsal, Windows and Linux ordinary-user physical acceptance with enrollment and preferences retained, explicit approval of immutable release staging and first stable cutover, and verified host updater state transition. The schema-5 publication guard remains in place until that separate transition is reviewed. No production changes are authorized here.

### Disposable schema transition rehearsal

Core CI now includes a hosted-runner-only Docker rehearsal using the immutable published schema-5 image from CI 177 (exact revision and classic config identity verified) and the same current schema-6 image tested/exported by CI. The unique labeled disposable volume holds synthetic Windows/Linux enrollment, revoked device, operator session and pending grant records. The test requires normal startup refusal before migration, explicit offline migration, unchanged ordinary records and empty helper table, old-image refusal after migration, authenticated new-server registry/default-disabled endpoints, then an explicit offline restore of a private synthetic backup and successful old-server authentication. The backup is never exported. No host updater state, registry aliases or installed devices are touched. This rehearsal is not production backup/restore approval and does not exercise the target's containerd backend or host updater journal. Actual result must be established by the exact CI run.
