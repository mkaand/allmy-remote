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
