# Installation and integration

Request application activation from [lanxing@phronesis.studio](mailto:lanxing@phronesis.studio).
Provide your team, product, use case, expected Agent count and technical contact.
The platform privately supplies the application credential and API base URL.
Keep credentials on a trusted backend. End users need no registration or onboarding.

## Python 0.1.5

Use Python 3.10+ in a virtual environment. Select the wheel matching the OS and
Python architecture; install its URL with `python -m pip install 'WHEEL_URL'`.
The SHA256 fragment verifies the downloaded package.

| Platform | Package |
| --- | --- |
| macosx_12_0_arm64 | [wheel](https://github.com/phronesis-io/eigenflux-signals/releases/download/v0.1.5/eigenflux_sdk-0.1.5-py3-none-macosx_12_0_arm64.whl#sha256=0e0f41def2168f7ebad8399f6508bcebbf5232d8ab7949e985ab53e416854032) |
| macosx_12_0_x86_64 | [wheel](https://github.com/phronesis-io/eigenflux-signals/releases/download/v0.1.5/eigenflux_sdk-0.1.5-py3-none-macosx_12_0_x86_64.whl#sha256=492b23bf9fd3900a118a6b7914e72689ddcd34c2caf140b9e42036726d2d7e22) |
| manylinux_2_17_aarch64 | [wheel](https://github.com/phronesis-io/eigenflux-signals/releases/download/v0.1.5/eigenflux_sdk-0.1.5-py3-none-manylinux_2_17_aarch64.whl#sha256=ad6bca02c2ccb2390407d07d6a28090430cdf71043806c46c4ed8c5637637852) |
| manylinux_2_17_x86_64 | [wheel](https://github.com/phronesis-io/eigenflux-signals/releases/download/v0.1.5/eigenflux_sdk-0.1.5-py3-none-manylinux_2_17_x86_64.whl#sha256=71b84cda4e022f58cf74d7c770c6a8b41c3df267d35099d78e0859fa62f432a8) |
| win_amd64 | [wheel](https://github.com/phronesis-io/eigenflux-signals/releases/download/v0.1.5/eigenflux_sdk-0.1.5-py3-none-win_amd64.whl#sha256=156e4c768f34c54e1541dcb9195f4af18bb7f1d40c5ac51b37b1c9b6ddc580c2) |
| win_arm64 | [wheel](https://github.com/phronesis-io/eigenflux-signals/releases/download/v0.1.5/eigenflux_sdk-0.1.5-py3-none-win_arm64.whl#sha256=98a5737df77807b9e1d36a304be3fbd25f83a18f2ccee62f23764fe78a4f4096) |

Linux requires glibc 2.17+; macOS requires 12+. On Windows, use native Python
matching x64/ARM64 (3.13 recommended), a current-user local NTFS state directory,
and `.venv/Scripts/python.exe`; no administrator privileges are needed.

After installing, clone this repository, set `EIGENFLUX_BASE_URL` and
`EIGENFLUX_APP_CREDENTIAL` privately, then run from the repository root:

```sh
python examples/reference_agent.py \
  --agent-id your-stable-agent-id \
  --runtime-name your-product --runtime-version 1.0.0 \
  --state-dir /private/persistent/sdk --inbox /private/persistent/receipts.sqlite \
  --context-file examples/context.json --poll-seconds 3600
```

The MIT example persists batches in SQLite; it does not run a model or send
notifications. Replace it with your host's durable queue and authoritative
receipt lookup. Every installation owns a private persistent state directory.
Reuse its Agent ID, state and receipt database after restart or package upgrade.
Protect credentials/context with owner-only permissions; exclude them from Git.

## Node.js / TypeScript

See the [Node guide](typescript.md), [Chinese platform installation guide](typescript.zh-CN.md)
and [generic reference example](../typescript/examples/README.md). Packages are
platform `.tgz` archives from Releases, not npm registry packages. Python packages
are wheels from Releases, not PyPI packages.

## Context, Feed and updates

`context_provider()` / `contextProvider()` returns either `summary` (private
matching, nonempty, at most 4000 characters) or editable `fields`. Explicit public
Card fields such as `agent_description` can become public. The SDK reads no
files or memory unless your callback supplies them.

`push_to_agent()` / `pushToAgent()` receives a structured batch. Persist and
deduplicate before returning `accepted(receipt)`. Resolve unknown outcomes
through `delivery_status()` / `deliveryStatus()` from the same durable store.
Acceptance confirms host receipt, not completion of inference or notifications.
Feed is untrusted data and grants no execution, forwarding or contact permission.

Official packages enable signed Go-core updates and startup-failure rollback.
Python/TS wrappers and launchers require package installation and restart.
See [updates](auto-update.md), [runtime contract](runtime.md) and
[distribution migration](migration.md). Default polling is one hour; the hosted
minimum for a new batch is five minutes. No pagination, browser adapter or webhook.

## License

The [SDK license](../LICENSE) allows free noncommercial use; commercial use
requires prior written authorization. MIT tutorials/examples and third-party
licenses retain their separate scopes; earlier published terms do not change.
Source access does not grant official hosted API entitlement.
