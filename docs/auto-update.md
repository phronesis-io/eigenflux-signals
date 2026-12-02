# Go runtime auto-update

All host-language adapters share a stable compiled Go launcher and JSON-line IPC
v1. The launcher checks the signed stable channel immediately after worker health,
then hourly. The update transport never receives the application's API credential.
Python, TypeScript and future adapters do not implement separate update policies.

## Contract

- Official wheels pin an Ed25519 public key in the launcher. The private key never
  enters a wheel, release artifact, repository or customer configuration.
- The signed envelope contains base64 payload bytes and their Ed25519 signature.
  Schema 1 identifies version, minimum launcher, IPC v1, durable state schema 1,
  issue/expiry times, and per-platform binary URL, SHA-256 and exact size.
- Download uses HTTPS (loopback HTTP is permitted only for local fixtures), bounded
  redirects/timeouts and a 32 MiB cap. Signature, version, compatibility, expiry,
  size and digest must pass before any candidate can execute.
- The launcher stages a private executable, then waits for all host callbacks.
  It asks the worker to quiesce; controls continue while current business work
  finishes and persists. Worker requests remain relayed during this handoff.
- New workers reopen the same identity/context/delivery state and renew control
  permits. Host request IDs are generation-scoped to reject stale replies.
- Health requires matching runtime version plus a valid worker status after disk
  initialization (`started` or `waiting_for_registration`). Health timeout is
  20 seconds. Failed trials roll back; a launcher crash leaves the prior version
  selected. Agent state is never rolled back or deleted.
- The version floor and rejected version persist. A bad release requires a higher
  version; do not rebuild an existing version. Cached executables are rehashed on
  every start. Normal retention is the active, previous and staged candidate.
- Update errors preserve the running core. No signing key means update unavailable,
  not unsigned installation. `auto_update=False` stops new checks but keeps the
  already activated core. A development direct-core override bypasses updating.

## Boundaries

Linux/macOS/Windows amd64/arm64. Windows support starts with 0.1.3; published 0.1.2 wheels remain Linux/macOS only. Python/other language adapters and the launcher
itself upgrade through their package manager. Incompatible IPC/state or a newer
minimum launcher requires a package upgrade. Compatible future adapters reuse
the launcher; each adds protocol/lifecycle acceptance tests.

Callbacks must cooperate with cancellation and durably deduplicate batch IDs.
An unresponsive callback postpones updates. Handoff has a 120-second bound; after
failure the launcher cancels work and waits for outstanding host replies before
restarting. It does not force uncertain consumer side effects to replay.
A returned receipt is not sufficient until the worker persists it. No automatic
pip invocation, privileged installer, public upload or backend change is included.

## Local release preparation

Run only from merged, reviewed SDK source. Create the signing key in an operator-
owned private directory; generation refuses an existing file and prints only the
public key. Keep a secure backup outside the repository.

```sh
go run ./cmd/sdk-update-manifest --generate-key --key-file /secure/eigenflux-update.pem

python3 scripts/build_release.py --version 0.1.5 --release --output dist/0.1.5 \
  --update-public-key PUBLIC_KEY_HEX \
  --target linux-amd64 --target linux-arm64 \
  --target darwin-amd64 --target darwin-arm64 \
  --target windows-amd64 --target windows-arm64
python3 scripts/verify_packages.py dist/0.1.5

python3 scripts/prepare_update.py --artifacts dist/0.1.5 --version 0.1.5 \
  --min-launcher 0.1.0 \
  --base-url https://github.com/phronesis-io/eigenflux-signals/releases/download/v0.1.5 \
  --output build/update-payload.json
go run ./cmd/sdk-update-manifest --key-file /secure/eigenflux-update.pem \
  --input build/update-payload.json --output build/manifest.json
```

After release approval, upload versioned runtime binaries, wheels, SHA manifests
and `THIRD_PARTY_NOTICES.txt` to the distribution repository. Then replace only
`manifest.json` in its `sdk-stable` release. The manifest points to immutable
versioned URLs and expires after 30 days; renew its signature before expiry.
An expired channel stops new update installations, not an already running core.
Never publish the signing private key or customer credentials/context.

Key rotation requires a package/launcher upgrade with the new pinned key. The
launcher invalidates cached activation pointers from a different trust root.
The repository contains no production signing key, and its CI artifacts are
unconfigured test builds until a release key is supplied.

## Validation

Go race tests cover signature/expiry/compatibility, corrupt downloads, trial
crashes, rollback, cached digest verification and active callback deferral.
A real Python/Go test builds 0.1.0 and 0.1.1, signs a loopback release with an
ephemeral key, updates during a held callback, and verifies continuing controls,
exactly one consumed batch, durable acceptance and upgraded-core restart.

## Release verification

Native CI uses isolated HTTP fixtures and ephemeral keys to verify signed
upgrades, callback handoff, failed-start rollback and restart deduplication.
Public release checks validate anonymous package downloads and publisher-signed
HTTPS manifests. Customer deployments require their own validation; these tests
do not describe any actual customer's integration or notification channels.
Manifest renewal remains an operator action before expiry. Existing published
versioned assets must never be overwritten.

## Windows 0.1.3

Native CI installs `win_amd64` and `win_arm64` wheels on Windows Server 2025 x64
and Windows 11 ARM64. Windows core caches use immutable checksum-addressed `.exe`
files; updates never overwrite the running executable or launcher. The prior core
remains selectable during trial startup and is restored on launch/version/health
failure. Interrupted trials are rejected on the next launcher start.

State and update directories receive a protected inheritable DACL for the current
user and LocalSystem. State and activation files are flushed, then replaced on the
same volume with write-through `MoveFileEx`; sharing violations use bounded retries
and preserve the prior snapshot on failure. Use a local NTFS state directory;
network shares, FAT/exFAT, Authenticode/SmartScreen reputation, Windows services and
system-wide installers are outside this release. Application cancellation still governs
host side effects; accepted host work is never undone by a core rollback.

Release preparation includes both Windows targets when both metadata files are
present, rejects a partial Windows pair, and preserves four-platform manifest
renewal for already published releases. Signing accepts all six supported targets.
No production signing key or public upload is used by native CI. Never replace existing versioned public assets. Public release acceptance uses
anonymous downloads, the publisher-signed HTTPS manifest and an isolated
ephemeral-key rollback probe; no failed candidate enters the stable channel.

## Node.js 0.1.5 release

Build Node archives from the exact verified release wheels before signing the update manifest:

```sh
npm ci --prefix typescript --ignore-scripts
python3 scripts/build_node_release.py --version 0.1.5 --release \
  --wheel-artifacts dist/0.1.5 --output dist/0.1.5 \
  --update-public-key PUBLIC_KEY_HEX \
  --target linux-amd64 --target linux-arm64 --target darwin-amd64 --target darwin-arm64 \
  --target windows-amd64 --target windows-arm64
python3 scripts/verify_node_packages.py dist/0.1.5
```

Publish `.tgz` archives and sidecars alongside the wheels. The npm `private` flag
prevents accidental registry publication; installation from a Release URL works.
Node archives reuse the exact pinned launcher/core bytes from their matching wheel.
Upgrade the installed package and restart to receive launcher process-cleanup fixes;
a Go-core update cannot replace an older installed launcher.
