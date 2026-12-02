# EigenFlux enterprise SDK

The compiled Go runtime owns registration, hourly Feed scheduling, control
permits, context updates, durable state and retry decisions. Python and the
TypeScript adapter own process lifecycle and host callbacks.
HTTP/JSON remains independently usable. See [TypeScript integration](typescript.md)
and its runnable Example Agent example.
The SDK source is available under the noncommercial LICENSE. Customer packages
contain native binaries and thin adapters. CI builds isolated test candidates;
o package publication or visibility change is performed by CI.

The official backend provides application-bound registration, context processing,
Feed batches and remote controls. Application activation is operator-controlled.
The reference example is synthetic; it does not describe any customer integration.

## Python integration

Install the wheel for your OS/architecture from the approved distribution channel.
Python 3.10+ is required. Pass these keyword arguments to `eigenflux_sdk.Client`:

| Parameter | Meaning |
| --- | --- |
| `base_url` | Official API root; HTTPS except loopback test servers |
| `app_credential` | Backend-owned application credential; never ship it in an end-user app |
| `external_agent_id` | Stable customer Agent identifier, scoped to the approved application |
| `runtime_name`, `runtime_version` | Agent product and version metadata |
| `state_dir` | Dedicated persistent directory; one active runtime may own it |
| `feed_poll_interval_seconds` | Requested cadence, default 3600; server policy determines the effective interval |
| `context_provider` | Optional callable returning exactly `{"summary": "..."}` or `{"fields": {...}}` |
| `push_to_agent` | Required callable receiving `FeedDelivery` and returning `DeliveryResult` |
| `delivery_status` | Optional authoritative resolver for a previous unknown delivery |
| `on_status` | Optional lightweight status callback; slow callbacks do not block control processing |
| `runtime_path` | Optional development entrypoint override; a direct core path bypasses the launcher |
| `auto_update` | Default true; checks signed core updates when the release build pins a public key |

`start()` launches asynchronously. `wait_until_ready()` waits for the binary IPC
handshake; `wait_until_registered()` waits for identity registration. `stop()`
stops only this client's owned runtime. A stopped Client object is not restarted;
construct a new Client with the same state directory. The context manager calls
start/ready/stop. It does not own the host application's main event loop.

The provider runs once per candidate round and again after rejected or changed
input. Equal normalized input does not advance its source revision during normal processing.
A terminal processing failure schedules a new revision after a persisted 30-second
backoff, including after restart. Transport retries retain the same revision. The Go core
persists context write intent before the API call, waits for applied matching
readiness, and then requests Feed. Provider input stays private unless explicit
public Card fields are supplied. Do not use a second concurrent context writer
for the same managed Agent without coordinating revisions.

Without a provider, the customer can populate context through the independent
HTTP API. The SDK waits for a ready matching projection rather than inventing
onboarding or silently using a generic baseline.

## Consumer contract

`FeedDelivery` carries `batch_id`, `sequence`, `agent_id`, `feed`, `items`, a local
`deadline_at` in milliseconds, and `cancelled`. IDs inside Feed data are strings.
The SDK forwards data; the host decides what the Agent does with it.

Return one of:

- `DeliveryResult.accepted(receipt)`: the host has durably accepted this batch.
- `DeliveryResult.busy(retry_after_seconds=5)`: definitely not accepted; retry is safe.
- `DeliveryResult.unknown()`: acceptance cannot be established; never blindly resend.

An exception, process death during delivery, cancellation without a definite
receipt, or malformed callback result is also unknown. Before invoking the
consumer, Go fsyncs the delivery intent. On restart, a `delivering` state becomes
`unknown`. Accepted batches are not delivered again; empty batches never call
the host. Only the latest batch and its delivery state are retained.

For unknown outcomes, `delivery_status` may return `accepted(receipt)`, `unknown()`,
or resolver-only `not_accepted()`. Only authoritative `not_accepted()` permits a
new delivery attempt. If no resolver is supplied, the SDK holds the unknown
batch, continues control checks, and does not fetch another batch over it. The
host should durably deduplicate `batch_id` in its own inbox. Do not return busy
or not_accepted after scheduling an action whose acceptance is uncertain.

Callbacks must check `delivery.cancelled` before accepting work and cooperate
with cancellation. Python cannot forcibly undo a host side effect or kill an
arbitrary user callback. Go stops waiting and preserves an unknown result while
its independent control loop continues. At most two Python callbacks run at once;
there is no unbounded callback queue. Callback exceptions are not logged or sent
verbatim because they may contain private information.

## Controls and recovery

Registration reports compiled SDK version, stable installation ID and a fresh
runtime instance ID. Application/Agent identity comes from server credentials and
bindings. Product/version headers are observations, not proof of official code.

Control runs independently every 30 seconds by default. Permits last at most
90 seconds, use Go's monotonic clock, and never persist across restart. A negative
policy or invalid credentials revoke current work immediately when observed.
Transient control errors cannot extend a permit. API calls always face the
server's current switches, cadence and quota even if the SDK has a local permit.
A disabled SDK keeps checking controls; initial disabled registration waits and
retries without doing business work.

The server persists a latest batch and monotonically increasing sequence. Go
persists the intended sequence before POST, then recovers through GET after a
lost response. An unknown server generation is not generated again under the
same sequence; a later round waits for server cadence. This conservatively skips
an uncertain round instead of claiming distributed exactly-once behavior.

State and lock files contain no credential or reusable authorization permit.
On POSIX, the directory is mode 0700 and snapshots are mode 0600. Use local durable
storage with atomic rename/fsync semantics and keep the same directory after
restart. Corrupt or mismatched state fails instead of being silently discarded.
Deleting customer state can remove local delivery knowledge; the host's durable
batch-ID inbox remains the final deduplication boundary.

## Build and validation

```sh
go test -race ./... -count=1
mkdir -p build
go build -trimpath -buildvcs=false -ldflags='-s -w' -o build/eigenflux-sdk-runtime ./cmd/eigenflux-sdk-runtime
PYTHONPATH=python python3 -m unittest discover -s tests -v
python3 scripts/build_release.py --version 0.1.0 --target linux-amd64 --target linux-arm64 --target darwin-amd64 --target darwin-arm64
python3 scripts/verify_packages.py dist
```

The build produces platform wheels and SHA-256 manifests locally. Windows
x64/ARM64 support starts with 0.1.3. The TypeScript adapter additionally builds
platform-specific npm archives with the same binaries and checksums;
see [its build and installed-package validation](typescript.md#local-package-validation).
No source archive, public release or registry upload is generated. Publishing
requires a separate action after PR merge and artifact review.

Go tests exercise state locking, crash-to-unknown recovery, busy/empty delivery,
permits, independent controls and restart deduplication. Python tests invoke the
real compiled runtime against an isolated HTTP fixture. These tests verify the
SDK boundary; production deployment and real host end-to-end acceptance are
separate from that fixture.

The existing control request also carries the latest coarse SDK state and fixed
failure code, including consumer busy/unknown. It never uploads Feed items,
private context or receipts. The operator sees this self-reported snapshot and
its server timestamp separately from exact server admission counters. It is not
an authorization fact or a complete delivery event log. Transient states between
control checks may not be observed.

## Runtime auto-update

The bundled Go launcher owns updates for all host wrappers. See
[auto-update and release preparation](auto-update.md). Python and TypeScript forward
callbacks and lifecycle commands; neither downloads updates nor runs a package manager automatically.
The registered SDK version identifies the running Go core; the installed Python
package version remains separately available as `eigenflux_sdk.__version__`.

## Hosted Feed timing

The hosted server enforces only a 300-second minimum between new generations per
Agent. SDK requested cadence is a scheduling preference, defaulting to 3600
seconds. Daily generation counters do not impose a quota. `next_poll_at` is a
current-cadence hint, not a reservation binding direct HTTP callers. Same-batch
retries do not regenerate content. Authentication, live binding, context readiness
and remote switches remain required.
