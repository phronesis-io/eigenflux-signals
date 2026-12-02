"""Real signed 0.1.0 -> 0.1.1 core update through the Python adapter."""
import hashlib
import json
import os
from pathlib import Path
import subprocess
import tempfile
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from eigenflux_sdk import DeliveryResult
import test_python_runtime

ROOT = Path(__file__).resolve().parents[1]


class AutoUpdateIntegration(unittest.TestCase):
    def test_signed_live_update_preserves_one_consumer_effect(self):
        fixture = test_python_runtime.RuntimeIntegration()
        fixture.setUp()
        self.addCleanup(fixture.doCleanups)
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        work = Path(directory.name)
        entered = threading.Event()
        available = threading.Event()
        release_consumer = threading.Event()
        self.addCleanup(release_consumer.set)
        applied = threading.Event()
        calls = []
        release_auth = []
        manifest = b""
        binary = b""

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *_):
                pass

            def do_GET(self):
                release_auth.append(self.headers.get("Authorization"))
                if self.path == "/manifest":
                    entered.wait(8)
                    raw = manifest
                else:
                    raw = binary
                self.send_response(200)
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

        server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=server.serve_forever, daemon=True).start()
        self.addCleanup(server.server_close)
        self.addCleanup(server.shutdown)
        origin = f"http://127.0.0.1:{server.server_port}"
        key = work / "key.pem"
        public_key = subprocess.check_output(
            ["go", "run", "./cmd/sdk-update-manifest", "--generate-key", "--key-file", str(key)],
            cwd=ROOT, text=True,
        ).strip()
        suffix = ".exe" if os.name == "nt" else ""
        baseline = work / ("eigenflux-sdk-runtime" + suffix)
        candidate = work / ("candidate" + suffix)
        launcher = work / ("eigenflux-sdk-launcher" + suffix)
        for version, path in (("0.1.0", baseline), ("0.1.1", candidate)):
            subprocess.run(["go", "build", "-ldflags", f"-s -w -X github.com/phronesis-io/eigenflux-sdk/internal/core.Version={version}",
                            "-o", str(path), "./cmd/eigenflux-sdk-runtime"], cwd=ROOT, check=True)
        flags = ("-s -w -X github.com/phronesis-io/eigenflux-sdk/internal/core.Version=0.1.0 "
                 f"-X github.com/phronesis-io/eigenflux-sdk/internal/supervisor.PublicKeyHex={public_key} "
                 f"-X github.com/phronesis-io/eigenflux-sdk/internal/supervisor.ManifestURL={origin}/manifest")
        subprocess.run(["go", "build", "-ldflags", flags, "-o", str(launcher), "./cmd/eigenflux-sdk-launcher"], cwd=ROOT, check=True)
        binary = candidate.read_bytes()
        target = subprocess.check_output(["go", "env", "GOOS", "GOARCH"], cwd=ROOT, text=True).strip().replace("\n", "-")
        payload = work / "payload.json"
        payload.write_text(json.dumps({
            "schema": 1, "version": "0.1.1", "min_launcher": "0.1.0", "ipc": 1, "state_schema": 1,
            "issued_at": int(time.time()) - 60, "expires_at": int(time.time()) + 3600,
            "artifacts": {target: {"url": origin + "/runtime", "size": len(binary), "sha256": hashlib.sha256(binary).hexdigest()}},
        }))
        signed = work / "manifest.json"
        subprocess.run(["go", "run", "./cmd/sdk-update-manifest", "--key-file", str(key), "--input", str(payload), "--output", str(signed)], cwd=ROOT, check=True)
        manifest = signed.read_bytes()
        fixture.binary = str(launcher)

        def status(state, reason):
            if state == "update_available":
                available.set()
            if state == "update_applied":
                applied.set()

        def push(delivery):
            calls.append(delivery.batch_id)
            entered.set()
            self.assertTrue(release_consumer.wait(10))
            self.assertFalse(delivery.cancelled)
            return DeliveryResult.accepted("durable-consumer-receipt")

        client = fixture.client(push, on_status=status).start()
        client.wait_until_registered()
        self.assertTrue(entered.wait(8))
        self.assertTrue(available.wait(8))
        before = fixture.control_count
        time.sleep(1.1)
        self.assertGreater(fixture.control_count, before, "update blocked independent controls")
        pointer = Path(fixture.directory.name) / "updates/active.json"
        self.assertIsNone(json.loads(pointer.read_text()).get("trial"), "update interrupted the callback")
        before_identity = json.loads((Path(fixture.directory.name) / "state.json").read_text())
        release_consumer.set()
        self.assertTrue(applied.wait(10), client.last_status)
        deadline = time.monotonic() + 5
        while "0.1.1" not in fixture.registrations and time.monotonic() < deadline:
            time.sleep(0.02)
        client.stop()
        self.assertIn("0.1.1", fixture.registrations)
        self.assertEqual(calls, ["stable-batch"])
        self.assertEqual(fixture.feed_calls, 1)
        durable = json.loads((Path(fixture.directory.name) / "state.json").read_text())
        self.assertEqual(durable["delivery"]["phase"], "accepted")
        for field in ("agent_id", "installation_id", "external_agent_id", "context"):
            self.assertEqual(durable[field], before_identity[field])
        self.assertEqual(json.loads(pointer.read_text())["active"]["version"], "0.1.1")
        self.assertNotIn("private-test-credential", pointer.read_text())
        self.assertTrue(release_auth)
        self.assertTrue(all(value is None for value in release_auth))
        release_requests = len(release_auth)
        restarted = fixture.client(push, auto_update=False).start()
        restarted.wait_until_registered()
        time.sleep(1)
        restarted.stop()
        self.assertEqual(fixture.registrations[-1], "0.1.1")
        self.assertEqual(len(release_auth), release_requests, "auto_update=False still checked release channel")
        self.assertEqual(calls, ["stable-batch"])
        self.assertEqual(fixture.feed_calls, 1)
