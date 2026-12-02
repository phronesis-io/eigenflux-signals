#!/usr/bin/env python3
"""Validate anonymous public wheels, HTTPS signed upgrades and isolated rollback."""
import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import subprocess
import sys
import tempfile
import threading
import time
import urllib.request
import venv
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

ROOT = Path(__file__).resolve().parents[1]
PUBLIC = "https://github.com/phronesis-io/eigenflux-signals/releases/download"
PUBLIC_KEY = "ef95fe4523f69f185557e4654a48c908647903f5baa6dc3707211bf27e3c2b5f"


def download(url):
    with urllib.request.urlopen(url, timeout=90) as response:
        return response.read()


def run(*args, **kwargs):
    return subprocess.run(list(args), cwd=ROOT, check=True, **kwargs)


def wait(predicate, description, timeout=90):
    deadline = time.monotonic() + timeout
    last_error = None
    while time.monotonic() < deadline:
        try:
            if predicate():
                return
        except (FileNotFoundError, PermissionError) as error:
            # A live Windows snapshot may be between write-through replacement
            # and handle closure. Inspectors retry without weakening SDK I/O.
            last_error = error
        time.sleep(.05)
    raise AssertionError(description) from last_error


def installed_checks(version, metadata, channel):
    import eigenflux_sdk
    sys.path.insert(0, str(ROOT / "tests"))
    import test_python_runtime
    from eigenflux_sdk import DeliveryResult

    assert eigenflux_sdk.__version__ == version
    package = Path(eigenflux_sdk.__file__).resolve().parent
    assert "site-packages" in str(package)
    suffix = ".exe" if os.name == "nt" else ""
    official = package / "bin" / ("eigenflux-sdk-launcher" + suffix)
    baseline = package / "bin" / ("eigenflux-sdk-runtime" + suffix)
    assert hashlib.sha256(official.read_bytes()).hexdigest() == metadata["launcher_sha256"]
    assert hashlib.sha256(baseline.read_bytes()).hexdigest() == metadata["runtime_sha256"]
    target = metadata["target"]
    evidence = {"version": version, "target": target, "wheel_install": True}

    def exercise(binary, action):
        fixture = test_python_runtime.RuntimeIntegration()
        fixture.setUp()
        fixture.binary = str(binary)
        effects = []
        def push(delivery):
            effects.append(delivery.batch_id)
            return DeliveryResult.accepted("durable-public-release-receipt")
        try:
            action(fixture, push, effects)
        finally:
            fixture.doCleanups()

    def official_smoke(fixture, push, effects):
        client = fixture.client(push).start()
        client.wait_until_registered()
        wait(lambda: json.loads((Path(fixture.directory.name) / "state.json").read_text()).get("delivery", {}).get("phase") == "accepted", "official wheel did not persist delivery")
        client.stop()
        assert effects == ["stable-batch"]
        assert version in fixture.registrations
    exercise(official, official_smoke)
    evidence["official_wheel_consumption"] = True

    with tempfile.TemporaryDirectory(prefix="sdk-release-acceptance-") as directory:
        work = Path(directory)
        old_core = work / ("eigenflux-sdk-runtime" + suffix)
        # No earlier Windows wheel exists. Only the fixture baseline version is
        # lowered; the target is the exact public publisher-signed release binary.
        run("go", "build", "-ldflags", "-s -w -X github.com/phronesis-io/eigenflux-sdk/internal/core.Version=0.1.2", "-o", str(old_core), "./cmd/eigenflux-sdk-runtime")
        def launcher(name, key, url):
            path = work / (name + suffix)
            flags = ("-s -w -X github.com/phronesis-io/eigenflux-sdk/internal/core.Version=0.1.2 "
                     f"-X github.com/phronesis-io/eigenflux-sdk/internal/supervisor.PublicKeyHex={key} "
                     f"-X github.com/phronesis-io/eigenflux-sdk/internal/supervisor.ManifestURL={url}")
            run("go", "build", "-ldflags", flags, "-o", str(path), "./cmd/eigenflux-sdk-launcher")
            return path
        public_launcher = launcher("public-acceptance", PUBLIC_KEY, f"{PUBLIC}/{channel}/manifest.json")
        def public_upgrade(fixture, push, effects):
            applied = threading.Event()
            client = fixture.client(push, on_status=lambda state, reason: applied.set() if state == "update_applied" else None).start()
            client.wait_until_registered()
            assert applied.wait(120), client.last_status
            wait(lambda: version in fixture.registrations, "public core failed to register")
            wait(lambda: json.loads((Path(fixture.directory.name) / "state.json").read_text()).get("delivery", {}).get("phase") == "accepted", "delivery not persisted")
            client.stop()
            pointer = json.loads((Path(fixture.directory.name) / "updates/active.json").read_text())
            assert pointer["active"]["version"] == version
            assert pointer["active"]["sha256"] == metadata["runtime_sha256"]
            assert effects == ["stable-batch"]
            restarted = fixture.client(push, auto_update=False).start()
            restarted.wait_until_registered()
            restarted.stop()
            assert fixture.registrations[-1] == version and effects == ["stable-batch"]
        exercise(public_launcher, public_upgrade)
        evidence["publisher_signed_https_upgrade"] = True
        evidence["channel"] = channel
        evidence["restart_no_duplicate_effect"] = True

        # Rollback is deliberately signed by an ephemeral key on loopback, never
        # by the publisher or on the public stable channel.
        key = work / "ephemeral.pem"
        ephemeral = subprocess.check_output(["go", "run", "./cmd/sdk-update-manifest", "--generate-key", "--key-file", str(key)], cwd=ROOT, text=True).strip()
        raw_manifest = b""
        bad_binary = b"not an executable"
        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *_):
                pass
            def do_GET(self):
                assert self.headers.get("Authorization") is None
                raw = raw_manifest if self.path == "/manifest" else bad_binary
                self.send_response(200)
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)
        server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        try:
            origin = f"http://127.0.0.1:{server.server_port}"
            def sign(release_version, url, digest, size):
                payload = work / (release_version + ".payload.json")
                signed = work / (release_version + ".manifest.json")
                payload.write_text(json.dumps({"schema":1,"version":release_version,"min_launcher":"0.1.0","ipc":1,"state_schema":1,"issued_at":int(time.time())-60,"expires_at":int(time.time())+3600,"artifacts":{target:{"url":url,"sha256":digest,"size":size}}}))
                run("go", "run", "./cmd/sdk-update-manifest", "--key-file", str(key), "--input", str(payload), "--output", str(signed))
                return signed.read_bytes()
            raw_manifest = sign(version, f"{PUBLIC}/v{version}/{metadata['runtime_file']}", metadata["runtime_sha256"], metadata["runtime_size"])
            rollback_launcher = launcher("rollback-acceptance", ephemeral, origin + "/manifest")
            def rollback(fixture, push, effects):
                nonlocal raw_manifest
                applied = threading.Event()
                client = fixture.client(push, on_status=lambda state, reason: applied.set() if state == "update_applied" else None).start()
                client.wait_until_registered()
                assert applied.wait(120), client.last_status
                wait(lambda: version in fixture.registrations, "good release not healthy")
                wait(lambda: json.loads((Path(fixture.directory.name) / "state.json").read_text()).get("delivery", {}).get("phase") == "accepted", "delivery not persisted")
                client.stop()
                before = json.loads((Path(fixture.directory.name) / "state.json").read_text())
                major, minor, patch = map(int, version.split("."))
                bad_version = f"{major}.{minor}.{patch + 1}"
                raw_manifest = sign(bad_version, origin + "/bad", hashlib.sha256(bad_binary).hexdigest(), len(bad_binary))
                restored = threading.Event()
                client = fixture.client(push, on_status=lambda state, reason: restored.set() if state == "update_rolled_back" else None).start()
                client.wait_until_registered()
                assert restored.wait(90), client.last_status
                wait(lambda: len(fixture.registrations) >= 4, "rollback core did not register")
                client.stop()
                pointer = json.loads((Path(fixture.directory.name) / "updates/active.json").read_text())
                after = json.loads((Path(fixture.directory.name) / "state.json").read_text())
                assert pointer["active"]["version"] == version and pointer["rejected"] == bad_version
                assert pointer.get("trial") is None
                for field in ("agent_id", "installation_id", "external_agent_id", "context"):
                    assert before[field] == after[field], field
                assert effects == ["stable-batch"] and fixture.feed_calls == 1
            exercise(rollback_launcher, rollback)
        finally:
            server.shutdown()
            server.server_close()
        evidence["isolated_failed_upgrade_restores_public_core"] = True
    Path("public-release-evidence.json").write_text(json.dumps(evidence, indent=2) + "\n")
    print(json.dumps(evidence))


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--version", required=True)
    parser.add_argument("--channel", default="sdk-stable")
    parser.add_argument("--installed", type=Path)
    args = parser.parse_args()
    assert re.fullmatch(r"\d+\.\d+\.\d+", args.version)
    assert args.channel in ("sdk-stable", "v" + args.version)
    if args.installed:
        installed_checks(args.version, json.loads(args.installed.read_text()), args.channel)
        return
    arch = "arm64" if platform.machine().lower() in ("arm64", "aarch64") else "amd64"
    system = {"Windows":"windows", "Darwin":"darwin", "Linux":"linux"}[platform.system()]
    tag = {"windows-amd64":"win_amd64", "windows-arm64":"win_arm64", "darwin-amd64":"macosx_12_0_x86_64", "darwin-arm64":"macosx_12_0_arm64", "linux-amd64":"manylinux_2_17_x86_64", "linux-arm64":"manylinux_2_17_aarch64"}[system + "-" + arch]
    with tempfile.TemporaryDirectory(prefix="sdk-public-wheel-") as directory:
        work = Path(directory)
        stem = f"eigenflux_sdk-{args.version}-py3-none-{tag}"
        metadata = json.loads(download(f"{PUBLIC}/v{args.version}/{stem}.manifest.json"))
        assert metadata["update_public_key"] == PUBLIC_KEY
        wheel = work / (stem + ".whl")
        wheel.write_bytes(download(f"{PUBLIC}/v{args.version}/{wheel.name}"))
        assert hashlib.sha256(wheel.read_bytes()).hexdigest() == metadata["wheel_sha256"]
        manifest = work / "metadata.json"
        manifest.write_text(json.dumps(metadata))
        venv.EnvBuilder(with_pip=True).create(work / "venv")
        python = work / "venv" / ("Scripts/python.exe" if os.name == "nt" else "bin/python")
        run(str(python), "-m", "pip", "install", "--no-index", "--no-deps", str(wheel))
        env = {**os.environ, "PYTHONPATH":""}
        run(str(python), str(ROOT / "scripts/test_installed.py"), env=env)
        run(str(python), str(Path(__file__).resolve()), "--version", args.version, "--channel", args.channel, "--installed", str(manifest), env=env)


if __name__ == "__main__":
    main()
