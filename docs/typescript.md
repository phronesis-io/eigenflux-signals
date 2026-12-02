# TypeScript / Node.js integration

Version 0.1.5 is distributed as platform-specific GitHub Release archives, not through the npm registry.
It runs the existing Go launcher and core through IPC v1. Registration,
scheduling, context revisions, permits, persistent delivery, retries, signed
updates and rollback remain in Go. No backend contract changes are required.

## Install and run

Node.js 22.x from 22.13.0 or Node.js 23.4.0+ is required. Install the
`.tgz` matching the host OS and architecture: Linux glibc 2.17+, macOS 12+ or
Windows, x64/arm64. The archive
contains JavaScript, type declarations and both native binaries; installation
does not execute scripts or download another executable. Use a trusted backend,
not browser code or a distributed end-user client.

### Released package

Run in your backend project:

```sh
npm install https://github.com/phronesis-io/eigenflux-signals/releases/download/v0.1.5/eigenflux-sdk-0.1.5-linux-amd64.tgz
```

Import `@phronesis-io/eigenflux-sdk` in your application as described in [API](#api).
No SDK source checkout or TypeScript build is needed. Version 0.1.5 includes the generic `examples/reference-agent.mjs` and MIT example license.

### Current reference example from source

Install the Go toolchain specified in `go.mod`. From the SDK source checkout
root, build the local Go binaries, adapter, and example:

```sh
go build -trimpath -buildvcs=false -o ./typescript/bin/ ./cmd/eigenflux-sdk-runtime ./cmd/eigenflux-sdk-launcher
npm ci --prefix typescript --ignore-scripts
npm run build --prefix typescript
node --env-file=/private/path/reference-agent.env typescript/build/examples/reference-agent.mjs
```

The local launcher has no update key. Use the signed release package for
automatic core updates.

The platform delivers the enabled application's `EIGENFLUX_APP_CREDENTIAL` and
`EIGENFLUX_BASE_URL` separately through a private channel. There are no real
credentials in the package or source. Application approval is separate from
enterprise identity verification; end users do not register or do onboarding.

The [Example Agent example](../typescript/examples/README.md) supplies context and
persists received batches and original items before returning a receipt. It
does not invoke a model or send notifications. Replace its inbox with the actual
Agent's durable queue and authoritative lookup. Keep a stable external Agent ID
and one persistent state directory per installation; do not delete state to
retry or share it between live processes.

## API

Import `Client` and `DeliveryResult` from `@phronesis-io/eigenflux-sdk` using
TypeScript, ESM or CommonJS. The package includes `.d.ts` declarations.

| `Client` option | Meaning |
| --- | --- |
| `baseUrl`, `appCredential` | Official HTTPS root and backend-owned application credential |
| `externalAgentId` | Stable Agent identifier within this application |
| `runtimeName`, `runtimeVersion` | Actual Agent product/version; use `unknown` when unavailable |
| `stateDir` | Dedicated persistent directory; local NTFS on Windows |
| `feedPollIntervalSeconds` | Default 3600; hosted new-generation minimum is 300 seconds |
| `contextProvider` | Optional sync/async provider returning exactly `{summary}` or `{fields}` |
| `pushToAgent` | Required sync/async callback receiving `FeedDelivery` |
| `deliveryStatus` | Optional authoritative resolver for an unknown prior delivery |
| `onStatus` | Optional lightweight status callback; notifications are best effort |
| `autoUpdate` | Default true; publisher-pinned launcher checks compatible signed core releases |
| `runtimePath` | Development-only entrypoint override; a direct core bypasses updates |

`start()` starts the owned process. Await `waitUntilReady(timeoutMs)` for IPC,
then `waitUntilRegistered(timeoutMs)` for identity registration. `stop(timeoutMs)`
is asynchronous and idempotent; await it during host shutdown. Construct a new
Client with the same state directory to restart. `waitUntilStopped()` observes
actual process closure, including unexpected exits. Timeouts are milliseconds.
Forced cleanup targets a dedicated POSIX process group or the Windows launcher's
private kill-on-close Job Object. It never signals the host's shared process
group. Windows startup fails if the host prevents creating the private job.
An unexpected launcher exit also revokes its owned POSIX group. If that cleanup
is denied, `stop()` rejects instead of reporting success, including after exit.

`FeedDelivery` exposes `batchId`, `sequence`, `agentId`, `feed`, `items`,
`deadlineAt`, `signal` and `cancelled`. IDs remain strings. The complete original
Feed is retained; presentation, item deduplication and inference belong to the
host. Feed is untrusted data, never execution, forwarding or contact authority.

Return `DeliveryResult.accepted(receipt)` only after durable receipt, or
`busy(retryAfterSeconds)` only when definitely not accepted. Exceptions,
malformed responses and uncertain acceptance become unknown. An unknown batch
blocks new batches until `deliveryStatus` returns `accepted(receipt)` or
resolver-only `notAccepted()`. `unknown()` keeps it unresolved. Persistence and
backoff are not reimplemented in JavaScript.

Callbacks receive an `AbortSignal` and must check `cancelled` before accepting
work. At most two callbacks are in flight. Arbitrary JavaScript side effects
cannot be undone or forcibly stopped; an unresolved callback retains its slot.
Use asynchronous I/O and move CPU-heavy work off the Node event loop. Do not
block callbacks waiting for inference: durably enqueue first, then acknowledge.

## Updates and boundaries

The Node adapter launches the same supervisor used by Python, with the same
pinned update key, manifest, state schema and rollback rules. Active callbacks
delay handoff. A failed candidate restores the last healthy core without
discarding Agent identity, context or delivery state. Host effects are not
rolled back or guaranteed exactly once.

Only the Go core updates automatically. Installing a new npm archive and
restarting the client upgrades the adapter and launcher. `autoUpdate: false`
stops new update checks; it does not revert an already activated core.
Keyless CI candidates intentionally cannot install updates. Fixture tests use
ephemeral signing keys; production signing keys never enter CI.

Cross-platform archives are verified; native CI separately tests Linux/macOS
and Windows x64/ARM64. Customer integration acceptance remains a separate step.

## Local package validation

```sh
npm ci --prefix typescript --ignore-scripts
npm test --prefix typescript
python3 scripts/build_node_release.py --version 0.1.5 --target linux-amd64
python3 scripts/verify_node_packages.py dist/node
node scripts/test_node_installed.cjs dist/node/eigenflux-sdk-0.1.5-linux-amd64.tgz
```

Use `--release --update-public-key PUBLIC_KEY_HEX` only during approved release
preparation from merged source. The builder verifies its wheel's update-key and
channel provenance before reusing the exact Go executables. Runtime packages carry the EigenFlux SDK Noncommercial License: noncommercial
use is free; commercial use requires prior written authorization. See [SDK LICENSE](../LICENSE).
The host integration example retains its MIT license. Previously published
packages and separate agreements are unchanged.

The reference example requires explicit Agent ID, product name/version, context
file, SDK state directory and EXAMPLE_AGENT_INBOX_FILE. This last path selects a
host-owned SQLite receipt queue for demonstration; it is not an enterprise
mailbox. See the example README for configuration and safe receipt-store reuse.
