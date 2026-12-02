#!/usr/bin/env python3
"""Build platform binary wheels locally, with licenses and compiled Go programs."""

import argparse
import base64
import csv
import hashlib
import io
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
TARGETS = {
    "linux-amd64": "manylinux_2_17_x86_64",
    "linux-arm64": "manylinux_2_17_aarch64",
    "darwin-amd64": "macosx_12_0_x86_64",
    "darwin-arm64": "macosx_12_0_arm64",
    "windows-amd64": "win_amd64",
    "windows-arm64": "win_arm64",
}


def third_party_notices() -> bytes:
    goroot = Path(subprocess.check_output(["go", "env", "GOROOT"], cwd=ROOT, text=True).strip())
    parts = ["Go runtime and standard library\n\n" + (goroot / "LICENSE").read_text()]
    modules = subprocess.check_output(
        ["go", "list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}} {{.Dir}}{{end}}{{end}}", "./cmd/eigenflux-sdk-runtime"], cwd=ROOT, text=True,
    )
    for line in sorted(set(modules.splitlines())):
        if line.strip():
            module, directory = line.split(" ", 1)
            parts.append(module + "\n\n" + (Path(directory) / "LICENSE").read_text())
    return "\n\n".join(parts).encode()


def build(version: str, target: str, output: Path, public_key: str = "", manifest_url: str = "https://github.com/phronesis-io/eigenflux-signals/releases/download/sdk-stable/manifest.json") -> Path:
    goos, goarch = target.split("-")
    binary_name = "eigenflux-sdk-runtime" + (".exe" if goos == "windows" else "")
    tag = f"py3-none-{TARGETS[target]}"
    wheel = output / f"eigenflux_sdk-{version}-{tag}.whl"
    info = f"eigenflux_sdk-{version}.dist-info"
    with tempfile.TemporaryDirectory(prefix="eigenflux-sdk-build-") as temporary:
        binary = Path(temporary) / binary_name
        subprocess.run(
            ["go", "build", "-trimpath", "-buildvcs=false", "-ldflags",
             f"-s -w -X github.com/phronesis-io/eigenflux-sdk/internal/core.Version={version}",
             "-o", str(binary), "./cmd/eigenflux-sdk-runtime"],
            cwd=ROOT, env={**os.environ, "GOOS": goos, "GOARCH": goarch, "CGO_ENABLED": "0"}, check=True,
        )
        launcher_name = "eigenflux-sdk-launcher" + (".exe" if goos == "windows" else "")
        launcher = Path(temporary) / launcher_name
        subprocess.run(
            ["go", "build", "-trimpath", "-buildvcs=false", "-ldflags",
             f"-s -w -X github.com/phronesis-io/eigenflux-sdk/internal/core.Version={version} "
             f"-X github.com/phronesis-io/eigenflux-sdk/internal/supervisor.PublicKeyHex={public_key} "
             f"-X github.com/phronesis-io/eigenflux-sdk/internal/supervisor.ManifestURL={manifest_url}",
             "-o", str(launcher), "./cmd/eigenflux-sdk-launcher"],
            cwd=ROOT, env={**os.environ, "GOOS": goos, "GOARCH": goarch, "CGO_ENABLED": "0"}, check=True,
        )
        runtime_file = f"eigenflux-sdk-runtime-{version}-{target}" + (".exe" if goos == "windows" else "")
        output.mkdir(parents=True, exist_ok=True)
        (output / runtime_file).write_bytes(binary.read_bytes())
        (output / runtime_file).chmod(0o755)
        (output / "THIRD_PARTY_NOTICES.txt").write_bytes(third_party_notices())
        files = {
            "eigenflux_sdk/__init__.py": re.sub(
                r'__version__ = "[^"]+"', f'__version__ = "{version}"',
                (ROOT / "python/eigenflux_sdk/__init__.py").read_text(),
            ).encode(),
            "eigenflux_sdk/client.py": (ROOT / "python/eigenflux_sdk/client.py").read_bytes(),
            "eigenflux_sdk/THIRD_PARTY_NOTICES.txt": third_party_notices(),
            f"eigenflux_sdk/bin/{binary_name}": binary.read_bytes(),
            f"eigenflux_sdk/bin/{launcher_name}": launcher.read_bytes(),
            f"{info}/METADATA": (
                f"Metadata-Version: 2.4\nName: eigenflux-sdk\nVersion: {version}\n"
                "Summary: EigenFlux enterprise SDK\n"
                "License-Expression: LicenseRef-EigenFlux-SDK-Noncommercial\n"
                "License-File: LICENSE\nLicense-File: licenses/Apache-2.0.txt\nLicense-File: NOTICE\n"
                "Requires-Python: >=3.10\n\n"
            ).encode(),
            f"{info}/WHEEL": f"Wheel-Version: 1.0\nGenerator: eigenflux-sdk-build\nRoot-Is-Purelib: false\nTag: {tag}\n".encode(),
        }
        # Include full terms both in the importable package and PEP 639 location.
        for name in ("LICENSE", "licenses/Apache-2.0.txt", "NOTICE"):
            content = (ROOT / name).read_bytes()
            files[f"eigenflux_sdk/{name}"] = content
            files[f"{info}/licenses/{name}"] = content
        records = io.StringIO()
        writer = csv.writer(records, lineterminator="\n")
        for name, content in sorted(files.items()):
            digest = base64.urlsafe_b64encode(hashlib.sha256(content).digest()).rstrip(b"=").decode()
            writer.writerow([name, f"sha256={digest}", len(content)])
        writer.writerow([f"{info}/RECORD", "", ""])
        files[f"{info}/RECORD"] = records.getvalue().encode()
        output.mkdir(parents=True, exist_ok=True)
        with zipfile.ZipFile(wheel, "w", compression=zipfile.ZIP_DEFLATED) as archive:
            for name, content in sorted(files.items()):
                entry = zipfile.ZipInfo(name)
                entry.create_system = 3
                entry.external_attr = (0o100755 if name.endswith((binary_name, launcher_name)) else 0o100644) << 16
                entry.compress_type = zipfile.ZIP_DEFLATED
                archive.writestr(entry, content)
        manifest = {"version": version, "target": target, "wheel": wheel.name,
                    "wheel_sha256": hashlib.sha256(wheel.read_bytes()).hexdigest(),
                    "runtime_file": runtime_file,
                    "runtime_size": binary.stat().st_size,
                    "launcher_sha256": hashlib.sha256(launcher.read_bytes()).hexdigest(),
                    "update_public_key": public_key,
                    "update_manifest_url": manifest_url,
                    "runtime_sha256": hashlib.sha256(binary.read_bytes()).hexdigest()}
        wheel.with_suffix(".manifest.json").write_text(json.dumps(manifest, indent=2) + "\n")
    return wheel


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--version", required=True)
    parser.add_argument("--target", action="append", choices=TARGETS, required=True)
    parser.add_argument("--output", type=Path, default=ROOT / "dist")
    parser.add_argument("--update-public-key", default="", help="pinned 32-byte Ed25519 public key in hex")
    parser.add_argument("--update-manifest-url", default="https://github.com/phronesis-io/eigenflux-signals/releases/download/sdk-stable/manifest.json")
    parser.add_argument("--release", action="store_true", help="require a pinned update key and HTTPS manifest")
    args = parser.parse_args()
    if args.update_public_key and not re.fullmatch(r"[0-9a-f]{64}", args.update_public_key):
        parser.error("update public key must be 64 lowercase hex characters")
    # Restrict values passed to Go's linker flag parser; no whitespace/quotes.
    if not re.fullmatch(r"https?://[A-Za-z0-9._:/%?=&+-]+", args.update_manifest_url):
        parser.error("invalid update manifest URL")
    if args.release and (not args.update_public_key or not args.update_manifest_url.startswith("https://")):
        parser.error("release requires update-public-key and HTTPS manifest URL")
    if not re.fullmatch(r"(?:0|[1-9][0-9]{0,8})\.(?:0|[1-9][0-9]{0,8})\.(?:0|[1-9][0-9]{0,8})", args.version):
        parser.error("version must be a numeric major.minor.patch")
    for target in args.target:
        print(build(args.version, target, args.output, args.update_public_key, args.update_manifest_url))


if __name__ == "__main__":
    main()
