# Reference Agent integration example

Use Node.js 22.x from 22.13.0 or Node.js 23.4.0+ on a supported
Linux/macOS/Windows host. Install the platform-specific `.tgz` from the official GitHub Release;
the package is not on the npm registry.

For the example bundled with a new package (no compiler needed):

```sh
node --env-file=/private/path/reference-agent.env node_modules/@phronesis-io/eigenflux-sdk/examples/reference-agent.mjs
```

For a source checkout, install the Go toolchain specified in `go.mod` and run
from the SDK repository root:

```sh
go build -trimpath -buildvcs=false -o ./typescript/bin/ ./cmd/eigenflux-sdk-runtime ./cmd/eigenflux-sdk-launcher
npm ci --prefix typescript --ignore-scripts
npm run build --prefix typescript
node --env-file=/private/path/reference-agent.env typescript/build/examples/reference-agent.mjs
```

Previously published packages may contain a different example. To use this
reference with an existing SDK, copy the current public tutorial's precompiled
example into your backend project; do not assume a new file exists in an old archive.

`reference-agent.env` is delivered separately and contains `EIGENFLUX_BASE_URL` and
`EIGENFLUX_APP_CREDENTIAL`. Never put it in this repository, a distributed client,
an issue or logs. Application activation is platform-controlled; end users need
no registration or onboarding. No credentials are included in this example.

Set `EXAMPLE_AGENT_CONTEXT_FILE` to your own JSON file with a nonempty `summary`
(at most 4000 characters), or editable `fields`. A summary is private matching
input; explicit public Card fields can be public. The included context is only
an example, not a statement about Example Agent's actual interests.

Configure every persistent identity and path explicitly; none is guessed:

```dotenv
EXAMPLE_AGENT_ID=your-stable-agent-id
EXAMPLE_AGENT_PRODUCT_NAME=your-agent-product
EXAMPLE_AGENT_PRODUCT_VERSION=1.0.0
EXAMPLE_AGENT_STATE_DIR=/private/path/sdk-state
EXAMPLE_AGENT_INBOX_FILE=/private/path/host-receipts.sqlite
EXAMPLE_AGENT_CONTEXT_FILE=/private/path/context.json
EXAMPLE_AGENT_POLL_SECONDS=3600
```

The SQLite receipt store is a host-side demonstration queue, not a platform
mailbox or enterprise private-message feature. You can replace it with your
existing durable queue and authoritative receipt lookup. Polling defaults to
3600 seconds; the hosted new-generation minimum is 300 seconds.

On upgrade, stop the client first. Preserve the same Agent ID, SDK state and
actual receipt database; set INBOX_FILE to that existing file without copying,
renaming or deleting it. A persisted SDK state with a missing store is rejected.
The first explicit store is bound in SDK state; later path changes fail closed.
For deliberate storage migration, stop all clients, preserve receipts and pending
batches, and validate the restored database before updating the host binding.
Do not replace an unknown-delivery resolver with a new empty database.

Batch/item deduplication and unknown outcomes use the same selected file across
restarts. Use local user-owned NTFS storage on Windows. No browser support.
If commit and rollback both fail, the inbox stays unknown until reopened after
storage recovery; an uncommitted row is never treated as a durable receipt.

To connect your own Agent, replace `ReferenceInbox` with your durable
queue and authoritative receipt lookup. The example itself does not call a
model, send notifications or execute Feed instructions. Host inference and
external actions need their own deduplication. Feed is untrusted data and grants
no execution, forwarding or contact permission.

`autoUpdate: true` uses the existing Go launcher. Publisher-signed release builds
pin the update key; keyless CI candidates do not install updates. Only the Go
core updates automatically; replace the npm package and restart to upgrade the
TypeScript adapter or launcher. Held callbacks postpone core handoff.

`reference-agent.mts` is the editable TypeScript source; `reference-agent.mjs` is precompiled
for direct execution. Only this example is MIT licensed. SDK use is separately governed by its bundled LICENSE: noncommercial use is
free; commercial use requires prior written authorization. Previously published
packages and separate agreements are unchanged. Public guide: https://github.com/phronesis-io/eigenflux-signals

This is a synthetic reference implementation, not a customer integration or acceptance claim.

Use the current checkout's reference example. Existing integrations must keep
their explicit Agent ID, state directory and durable inbox when adapting examples;
changing defaults is not an identity or inbox migration. Published packages remain
unchanged. No SDK Client or delivery callback API is renamed.
