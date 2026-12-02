# Signed runtime release contract

The update module and local signing command provide the trust/persistence layer
for the Go launcher. They do not publish artifacts or replace host packages.

Schema 1 uses an Ed25519-signed base64 JSON payload. It includes numeric version,
minimum launcher, IPC v1, state schema 1, issue/expiry times and per-platform URL,
SHA-256 and exact binary size. Unknown fields, invalid signatures, expired or
incompatible payloads, unsafe transport and oversized binaries are rejected.

The launcher pins the public key at build time; customer API credentials are
never sent to release servers. Signing keys remain in private operator files.
`cmd/sdk-update-manifest --generate-key --key-file PATH` creates a new mode-0600
PKCS8 key without overwriting and prints only its public key. Signing uses
`--key-file PATH --input PAYLOAD_JSON --output NEW_MANIFEST_JSON`; it does not
upload or publish.

Installation stages a verified executable before atomically persisting a trial.
Only successful worker health permits activation. A restart rejects an unfinished
trial and keeps the previous active release. The version floor and rejected
version survive restart; candidates never automatically downgrade. Cached active
executables are rehashed before selection. New package trust roots invalidate
old activation pointers. Core identity, context and delivery state remain separate.

The active and previous executable remain available for rollback. Superseded
managed artifacts and abandoned staging files are cleaned within the update
cache. Signature and digest validation apply before execution; local state is
kept in a private directory with atomic rename and fsync.
