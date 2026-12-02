# Source publication and release procedure

The public repository starts from a reviewed source snapshot, without prior Git
history, branches, issues, release descriptions or old installation archives.
Keep the original repositories private and archived. Package and Go module
names are preserved.

## Before publishing

- Merge reviewed changes only after the five required CI jobs pass.
- Export tracked files from that exact main commit into a fresh repository;
  never copy `.git`, build outputs, environment files or operator state.
- Scan the exact snapshot, PNG metadata, archive member names and text contents
  for credentials, private keys, internal paths and real integration records.
  Retain the scanned hashes and evidence privately.
- Preserve LICENSE, NOTICE, the Apache basis, MIT examples and third-party notices.
- Apply both `.github/rulesets/` policies; read back the effective rules on main.
  Only administrators may merge after CI. Policy files alone do not enforce it.
- Run native Linux/macOS/Windows x64/ARM64 CI on the public snapshot.

## Distribution

Publish source, tutorials, six platform wheels and Node archives in this
repository. Build from reviewed main, verify package hashes and license contents,
then sign the update payload using the operator-owned Ed25519 key outside Git
and Actions. Never upload that key. Verify that its derived public key matches
the pinned trust root; keep an independently secured backup and recovery plan.

Publish immutable versioned assets before changing `sdk-stable/manifest.json`.
Renew the signed manifest before its 30-day expiry. Run the public-release
acceptance workflow against anonymous downloads to exercise installation, signed
HTTPS updates, durable delivery and rollback on all native runners.

See [migration](migration.md) before retiring an old distribution URL. Old
launchers require a package upgrade and restart; core-only updates cannot change
their pinned URL. A code license grants no official hosted API entitlement.
