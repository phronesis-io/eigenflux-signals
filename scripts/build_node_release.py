#!/usr/bin/env python3
"""Build per-platform npm archives from the existing Go wheel artifacts."""

import argparse
import hashlib
import json
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import zipfile

import build_release
import verify_packages

ROOT = Path(__file__).resolve().parents[1]
TARGETS = {
    "linux-amd64": ("linux", "x64"),
    "linux-arm64": ("linux", "arm64"),
    "darwin-amd64": ("darwin", "x64"),
    "darwin-arm64": ("darwin", "arm64"),
    "windows-amd64": ("win32", "x64"),
    "windows-arm64": ("win32", "arm64"),
}
DEFAULT_MANIFEST_URL = "https://github.com/phronesis-io/eigenflux-signals/releases/download/sdk-stable/manifest.json"
EXAMPLES = ("reference-agent.mts", "reference-agent.mjs", "context.json", "README.md", "LICENSE")


def npm_command() -> str:
    command = shutil.which("npm.cmd") or shutil.which("npm")
    if not command:
        raise RuntimeError("npm is required")
    return command


def validate_options(version: str, public_key: str, manifest_url: str, release: bool) -> None:
    if not re.fullmatch(r"(?:0|[1-9][0-9]{0,8})\.(?:0|[1-9][0-9]{0,8})\.(?:0|[1-9][0-9]{0,8})", version):
        raise ValueError("version must be numeric major.minor.patch")
    if public_key and not re.fullmatch(r"[0-9a-f]{64}", public_key):
        raise ValueError("update public key must be 64 lowercase hex characters")
    if not re.fullmatch(r"https?://[A-Za-z0-9._:/%?=&+-]+", manifest_url):
        raise ValueError("invalid update manifest URL")
    if release and (not public_key or not manifest_url.startswith("https://")):
        raise ValueError("release requires a pinned update key and HTTPS manifest URL")


def wheel_binaries(wheel: Path, version: str, target: str, public_key: str, manifest_url: str = DEFAULT_MANIFEST_URL) -> tuple[dict, dict[str, bytes]]:
    metadata = json.loads(wheel.with_suffix(".manifest.json").read_text())
    assert metadata["version"] == version and metadata["target"] == target, "wheel identity mismatch"
    assert metadata["update_public_key"] == public_key, "wheel update public key mismatch"
    assert "update_manifest_url" in metadata, "wheel metadata missing update manifest URL; use a fresh wheel-artifacts directory"
    assert metadata["update_manifest_url"] == manifest_url, "wheel update manifest URL mismatch; use a fresh wheel-artifacts directory"
    assert hashlib.sha256(wheel.read_bytes()).hexdigest() == metadata["wheel_sha256"], "wheel checksum mismatch"
    suffix = ".exe" if target.startswith("windows-") else ""
    binaries = {}
    with zipfile.ZipFile(wheel) as archive:
        assert len(archive.namelist()) == len(set(archive.namelist())), "duplicate wheel members"
        for kind in ("runtime", "launcher"):
            name = f"eigenflux-sdk-{kind}{suffix}"
            data = archive.read("eigenflux_sdk/bin/" + name)
            assert hashlib.sha256(data).hexdigest() == metadata[f"{kind}_sha256"], "binary checksum mismatch"
            verify_packages.validate_windows_target(data, wheel.name)
            verify_packages.validate_macos_target(data, wheel.name)
            binaries[name] = data
        binaries["THIRD_PARTY_NOTICES.txt"] = archive.read("eigenflux_sdk/THIRD_PARTY_NOTICES.txt")
        for name in ("LICENSE", "licenses/Apache-2.0.txt"):
            assert archive.read("eigenflux_sdk/" + name) == (ROOT / name).read_bytes(), "wheel license mismatch; rebuild before reuse"
    return metadata, binaries


def build(version: str, target: str, output: Path, wheel_artifacts: Path, public_key: str = "", manifest_url: str = "https://github.com/phronesis-io/eigenflux-signals/releases/download/sdk-stable/manifest.json") -> Path:
    wheel = wheel_artifacts / f"eigenflux_sdk-{version}-py3-none-{build_release.TARGETS[target]}.whl"
    if not wheel.exists():
        wheel = build_release.build(version, target, wheel_artifacts, public_key, manifest_url)
    metadata, binaries = wheel_binaries(wheel, version, target, public_key, manifest_url)
    with tempfile.TemporaryDirectory(prefix="eigenflux-sdk-node-") as temporary:
        stage = Path(temporary) / "package"
        stage.mkdir()
        compiled = ROOT / "typescript/dist"
        assert (compiled / "index.js").is_file() and (compiled / "index.d.ts").is_file(), "compile the TS adapter first"
        (stage / "dist").mkdir()
        for path in sorted(compiled.rglob("*")):
            assert not path.is_symlink(), "compiled symlinks are not distributable"
            if path.is_file():
                assert path.name.endswith((".js", ".d.ts")), "unexpected compiler output"
                destination = stage / "dist" / path.relative_to(compiled)
                destination.parent.mkdir(parents=True, exist_ok=True)
                destination.write_bytes(path.read_bytes())
        (stage / "bin").mkdir()
        for name, data in binaries.items():
            destination = stage / name if name == "THIRD_PARTY_NOTICES.txt" else stage / "bin" / name
            destination.write_bytes(data)
            if name != "THIRD_PARTY_NOTICES.txt":
                destination.chmod(0o755)
        (stage / "examples").mkdir()
        for name in EXAMPLES:
            source = ROOT / ("typescript/build/examples" if name.endswith(".mjs") else "typescript/examples") / name
            assert source.is_file() and not source.is_symlink(), "missing approved host example"
            (stage / "examples" / name).write_bytes(source.read_bytes())
        package = json.loads((ROOT / "typescript/package.json").read_text())
        allowed = ("name", "description", "license", "type", "main", "types", "exports", "engines", "files")
        package = {name: package[name] for name in allowed}
        package.update(version=version, private=True, os=[TARGETS[target][0]], cpu=[TARGETS[target][1]])
        (stage / "package.json").write_text(json.dumps(package, indent=2) + "\n")
        for name in ("LICENSE", "NOTICE", "licenses/Apache-2.0.txt"):
            destination = stage / name
            destination.parent.mkdir(parents=True, exist_ok=True)
            destination.write_bytes((ROOT / name).read_bytes())
        (stage / "README.md").write_text(
            "# EigenFlux SDK for Node.js\n\n"
            "Noncommercial use is free; commercial use requires prior written authorization.\n"
            "See LICENSE and licenses/Apache-2.0.txt; contact lanxing@phronesis.studio.\n"
            "MIT examples and third-party components retain their own licenses.\n"
            "Platform-specific SDK. Node.js 22.x from 22.13.0 or Node.js 23.4.0+.\n"
            "The Go launcher and core retain scheduling, durable state, signed updates and rollback.\n"
            "The adapter owns host callbacks and child-process lifecycle only.\n"
            "Follow examples/README.md for the Example Agent integration. Keep credentials on a trusted backend.\n"
            "Official release builds pin the publisher update key; keyless test builds cannot update.\n"
            "Auto-update covers the Go core; install a new npm package to upgrade the adapter or launcher.\n"
        )
        packed = json.loads(subprocess.check_output(
            [npm_command(), "pack", "--ignore-scripts", "--json", "--pack-destination", temporary], cwd=stage, text=True,
        ))
        assert len(packed) == 1 and Path(packed[0]["filename"]).name == packed[0]["filename"]
        output.mkdir(parents=True, exist_ok=True)
        artifact = output / f"eigenflux-sdk-{version}-{target}.tgz"
        shutil.copyfile(Path(temporary) / packed[0]["filename"], artifact)
        result = {"version": version, "target": target, "package": artifact.name,
                  "package_sha256": hashlib.sha256(artifact.read_bytes()).hexdigest(),
                  "runtime_sha256": metadata["runtime_sha256"], "launcher_sha256": metadata["launcher_sha256"],
                  "update_public_key": public_key, "update_manifest_url": manifest_url, "source_wheel_sha256": metadata["wheel_sha256"]}
        artifact.with_suffix(".manifest.json").write_text(json.dumps(result, indent=2) + "\n")
        return artifact


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--version", required=True)
    parser.add_argument("--target", action="append", choices=TARGETS, required=True)
    parser.add_argument("--output", type=Path, default=ROOT / "dist/node")
    parser.add_argument("--wheel-artifacts", type=Path, default=ROOT / "build/node-wheels")
    parser.add_argument("--update-public-key", default="")
    parser.add_argument("--update-manifest-url", default="https://github.com/phronesis-io/eigenflux-signals/releases/download/sdk-stable/manifest.json")
    parser.add_argument("--release", action="store_true")
    args = parser.parse_args()
    try:
        validate_options(args.version, args.update_public_key, args.update_manifest_url, args.release)
    except ValueError as error:
        parser.error(str(error))
    subprocess.run([npm_command(), "run", "build"], cwd=ROOT / "typescript", check=True)
    for target in args.target:
        print(build(args.version, target, args.output.resolve(), args.wheel_artifacts.resolve(), args.update_public_key, args.update_manifest_url))


if __name__ == "__main__":
    main()
