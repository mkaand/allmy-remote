# Schema 5 development gate

This branch adds Linux enrollment and telemetry, retaining the Windows-only
media capability. The existing schema-4 production updater remains unchanged
and rejects schema-5 images. The publisher also refuses schema-5 publication
until a separately approved release transition is ready.

Normal server startup refuses existing schema 1–4 databases instead of
migrating them. A fresh database initializes schema 5. The explicit
`migrate-schema` maintenance command performs the table reconstruction
transactionally and preserves device identities, credentials, timestamps,
metadata, operators, sessions and enrollment grants.

Do not run this command on production now. A future owner-approved maintenance
procedure must stop updater and server, validate and preserve a recoverable
schema-4 backup, establish exclusive database access, run the migration,
validate the new database and runtime, install a schema-5-compatible host
updater with tested recovery semantics, and only then lift the publication
gate. An old schema-4 image cannot be used against a migrated database.
Restoration of the pre-migration database requires explicit authorization.
