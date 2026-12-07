# Historical schema 4 to 5 transition (owner approval required)

The reference deployment completed this transition and accepted the schema-5 updater and monotonic timer. This is the historical migration sequence, not the procedure for new installs. The temporary promotion workflow has been retired after acceptance; any remaining schema-4 installation requires a separately reviewed migration and must not automatically consume schema-5 images. See [fresh installation](self-hosted-installation.md).

Production remains schema 4 until a separately approved maintenance operation.
Normal server startup refuses existing schema 1–4; a fresh database initializes
schema 5. The explicit `migrate-schema` command reconstructs the devices table
transactionally and preserves existing identities, credentials, timestamps,
metadata, operators, sessions and enrollment grants. It must never run while
the normal server or updater is running.

## Release and migration order

1. Pass all branch CI, including cross-platform agent release set, migration
   tests, updater regression and publication tests. Obtain explicit approval
   to merge. Trusted master CI stages the tested image by immutable digest,
   revision and version aliases; it does not modify `preview`.
2. On the actual host, audit the current release, configuration fingerprint,
   volume, SQLite ownership/integrity, updater/timer state, pending journals
   and cleanup ledger, disk availability and candidate immutable identity.
   Use disposable data for isolated migration and recovery rehearsal. No live
   mutation until the owner accepts the maintenance plan.
3. With explicit approval, stop the timer, establish exclusive updater lock,
   verify no running updater or transaction, and stop only the target server.
   Retain the accepted schema-4 image and take a single consistent private
   SQLite recovery backup after verifying the server is stopped, WAL is
   checkpointed and no volume writer remains. Preserve exact root-private
   updater state and installed code. Verify the backup's integrity and schema.
   A backup is justified here by the irreversible schema boundary, not per
   routine update. Do not copy live WAL databases as ordinary files.
4. Under a durable install-journal marker and continued timer disablement,
   verify the candidate identity and existing Compose contract, run the
   explicit migration with the candidate image and existing private volume
   as UID/GID 65532, then validate schema 5, integrity, ownership and data
   preservation. Recreate only the server using the candidate immutable digest.
   Install the reviewed schema-5 updater and bootstrap accepted state to the
   candidate with previous=null. Preserve rejected ledger; old-schema cleanup
   obligations must be reviewed separately, not silently dropped. Retain the
   schema-4 rollback image outside automatic cleanup.
5. Verify the new server and updater under the actual systemd read-only
   volume sandbox, including container contract and all disabled media routes.
   Complete Windows presence regression before admitting new enrollment.
   If the transition fails, keep the timer disabled and journal intact;
   restore schema-4 database and updater/image state only with explicit
   authorization, before permitting new schema-5 user data. Never start the
   schema-4 image against schema 5.
6. After owner accepts host verification, explicitly dispatch
   `promote-preview.yml` with the accepted master revision, sequence and digest.
   Promotion checks immutable aliases and image identity without a rebuild.
   Confirm `preview` matches the accepted digest, complete install journal
   handling and verify NO_UPDATE under the actual sandbox before re-enabling
   the timer. Only then perform Linux production enrollment and acceptance.
7. A later explicit change may restore routine automatic discovery publication
   for schema-5 releases. The transition is not a permanent manual release
   policy. Retire the schema-4 recovery image and backup only after separately
   approved cleanup and acceptance. No broad prune.

This is a design and test gate, not an executable production runbook or
authorization. The migration rehearsal and host-specific command sequence
must be verified before step 3. The normal schema-5 updater rejects all
schema-4 images and databases. It does not migrate databases automatically.
