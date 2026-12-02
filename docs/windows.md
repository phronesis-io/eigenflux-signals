# Windows native SDK 0.1.3

Release 0.1.3 provides Windows x64/ARM64 wheels and executable updates alongside
Linux/macOS packages. Existing 0.1.2 assets are unchanged.

## Installation

Use the versioned wheels and SHA256-pinned commands in the
[public integration guide](https://github.com/phronesis-io/eigenflux-signals#readme).
Match Python architecture: `win_amd64` for x64 and `win_arm64` for native ARM64.
Native acceptance uses Python 3.13. Downloaded wheels can be installed locally:

```powershell
python -m venv .venv
$wheel = (Get-ChildItem downloads/*win_amd64.whl).FullName
& .venv/Scripts/python.exe -m pip install --no-index --no-deps $wheel
```

Use `*win_arm64.whl` on ARM64. Configure the same application credential, stable
Agent ID, context provider and durable delivery callbacks as the public tutorial.
Keep credentials on the trusted backend and use one persistent state directory
per client. Registering is not permission to contact users or execute Feed text.

Choose a current-user-owned local NTFS directory, such as a dedicated directory
under `%LOCALAPPDATA%`. Spaces and Unicode paths are covered by the storage and
rollback tests. Directories use protected user/LocalSystem ACLs. Existing managed files are checked
by non-reparse handles: broad file ACLs are rejected even when the parent is
private, and concurrent write/delete handles are excluded during validation.
Untrusted executable caches are ignored or replaced by a fresh verified download;
untrusted state/pointer files fail closed. Failure to secure or replace state fails closed. No administrator or Windows service installation
is required. Do not copy live state directories between concurrently running clients.

## Updates and rollback

Release wheels pin the publisher key and check signed platform-specific artifacts
at startup and hourly. CI wheels without a pinned key report update unavailable;
CI exercises updating with separate loopback manifests and ephemeral test keys.
An installed Python wrapper and launcher upgrade still requires a new wheel and
client restart. Never overwrite a running executable: downloaded cores have
checksum-addressed `.exe` paths. Existing callbacks finish before handoff.

A startup failure, invalid executable, version mismatch or health timeout rejects
the trial and restores the prior verified core (or bundled baseline). Unfinished
trials are rejected after launcher interruption. Identity, context and durable
consumer acceptance are preserved; uncertain host side effects are never replayed
without authoritative resolution.

## Acceptance and limits

- Windows Server 2025 x64 and Windows 11 ARM64 native Go runtime/storage tests.
- Native wheel build, PE architecture/hash checks and fresh-venv installation.
- Real Python/Go callbacks and signed core upgrade through an installed wrapper.
- Active-callback deferral, failed launch/health rollback, previous-updated-core
  recovery, rejected-version persistence and no duplicate accepted delivery.
- Linux/macOS race, protocol and package regression checks remain required.
- Authenticode/SmartScreen reputation, system-wide installers, Windows services,
  network shares and FAT/exFAT state storage are outside this release. Other Windows
  versions and customer desktop deployment require their own acceptance.

Both Windows architectures must appear in the signed manifest. Never repack or
replace published versions. Private `Public SDK release acceptance` runs validate
anonymous installation, publisher-signed HTTPS upgrades and isolated rollback on
Windows x64/ARM64, Linux and macOS. Failed candidates use ephemeral keys only.


Storage failures never commit speculative activation pointers in memory. A blocked
pointer replacement can retry the same signed version once the lock is released.
Unix cached executables restored without execute permission regain mode 0700
before reuse; Windows executable cache files are not overwritten while running.

Cached cores are revalidated immediately before every launch, including initial
startup and rollback. The same ACL/hash-verified handle remains open until process
creation completes. A pre-existing WRITE_DAC handle can change the DACL, but cannot
obtain data-write access across this pinned launch window. Failed starts release
the pin for retry. Already-executable Unix caches require no chmod, so macOS
immutable executable caches remain usable.
