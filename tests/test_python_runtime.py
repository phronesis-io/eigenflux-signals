import json
import os
import socket
from pathlib import Path
import tempfile
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

from eigenflux_sdk import Client, DeliveryResult


class RuntimeIntegration(unittest.TestCase):
    def setUp(self):
        self.directory = tempfile.TemporaryDirectory()
        self.addCleanup(self.directory.cleanup)
        self.disabled = threading.Event()
        self.feed_calls = 0
        self.control_count = 0
        self.registrations = []
        self.lose_post_response = False
        self.feed = {"batch": {"status": "none", "sequence": 0}}
        self.context_revision = 0
        self.context_writes = 0
        self.authorization = []
        self.reported_unknown = threading.Event()
        owner = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *_):
                pass

            def do_GET(self):
                self.handle_api()

            def do_POST(self):
                self.handle_api()

            def do_PUT(self):
                self.handle_api()

            def handle_api(self):
                owner.authorization.append(self.headers.get("Authorization"))
                length = int(self.headers.get("Content-Length", 0))
                body = json.loads(self.rfile.read(length)) if length else {}
                policy = {"business_enabled": not owner.disabled.is_set(), "reason": "APP_DISABLED",
                          "policy_revision": "global:app:agent", "valid_for_seconds": 90, "next_control_check_seconds": 1,
                          "effective_feed_poll_interval_seconds": 3600}
                if self.path.endswith("/installations"):
                    owner.assertEqual(body["feed_poll_interval_seconds"], 3600)
                    owner.assertEqual(body["runtime_name"], "reference-agent")
                    owner.registrations.append(body["sdk_version"])
                    data = {"agent": {"agent_id": "1", "app_id": "partner"},
                            "installation": {"installation_id": "install"}, "policy": policy}
                elif self.path.endswith("/control:check"):
                    owner.control_count += 1
                    if body.get("sdk_state") == "delivery_unknown":
                        owner.assertIn(body.get("sdk_failure_code"), {"consumer_outcome_unknown", "awaiting_consumer_resolution"})
                        owner.assertEqual(set(body), {"installation_id", "runtime_instance_id", "sdk_state", "sdk_failure_code"})
                        owner.reported_unknown.set()
                    data = policy
                elif self.path.endswith("/context"):
                    if self.command == "PUT":
                        owner.context_revision = body["source_revision"]
                        owner.context_writes += 1
                    if owner.context_revision == 0:
                        self.reply(404, {"code": 404, "error": {"code": "CONTEXT_NOT_FOUND"}})
                        return
                    data = {"source_revision": owner.context_revision, "status": "ready",
                            "applied_matching_version": owner.context_revision}
                elif self.path.endswith("/feed"):
                    if self.command == "POST":
                        owner.feed_calls += 1
                        owner.feed = {"batch": {"status": "ready", "sequence": 1, "batch_id": "stable-batch",
                                                "matching_version": 1, "item_count": 1,
                                                "next_poll_at": int(time.time() * 1000) + 3600000},
                                      "feed": {"schema_version": "integration.feed.v1", "matching_version": 1,
                                               "items": [{"item_id": "9007199254740993", "summary": "Personalized data"}]}}
                    data = owner.feed
                    if self.command == "POST" and owner.lose_post_response:
                        owner.lose_post_response = False
                        self.connection.shutdown(socket.SHUT_RDWR)
                        self.connection.close()
                        return
                else:
                    self.reply(404, {"code": 404})
                    return
                self.reply(200, {"code": 0, "data": data})

            def reply(self, status, data):
                raw = json.dumps(data).encode()
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(raw)))
                self.end_headers()
                self.wfile.write(raw)

        self.server = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.addCleanup(self.server.server_close)
        self.addCleanup(self.server.shutdown)
        self.binary = os.environ.get("EIGENFLUX_SDK_RUNTIME", str(Path(__file__).resolve().parents[1] / "build/eigenflux-sdk-runtime"))

    def client(self, push, **kwargs):
        client = Client(base_url=f"http://127.0.0.1:{self.server.server_port}",
                        app_credential="private-test-credential", external_agent_id="customer-agent",
                        runtime_name="reference-agent", runtime_version="2.0", state_dir=self.directory.name,
                        runtime_path=self.binary, push_to_agent=push,
                        context_provider=lambda: {"summary": "Private personalized focus"}, **kwargs)
        self.addCleanup(client.stop)
        return client

    def test_compiled_core_context_delivery_and_restart(self):
        delivered = threading.Event()
        calls = []

        def push(delivery):
            self.assertFalse(delivery.cancelled)
            self.assertEqual(delivery.items[0]["item_id"], "9007199254740993")
            calls.append(delivery.batch_id)
            delivered.set()
            return DeliveryResult.accepted("durable-receipt")

        client = self.client(push).start()
        client.wait_until_ready()
        client.wait_until_registered()
        self.assertTrue(delivered.wait(8))
        # Let the response reach the compiled core before a normal stop.
        deadline = time.monotonic() + 3
        while client.last_status != "delivered" and time.monotonic() < deadline:
            time.sleep(0.02)
        client.stop()
        state = json.loads((Path(self.directory.name) / "state.json").read_text())
        self.assertEqual(state["delivery"]["phase"], "accepted")
        self.assertEqual(self.context_writes, 1)
        self.assertEqual(self.feed_calls, 1)
        self.assertNotIn("private-test-credential", json.dumps(state))
        restarted = self.client(push).start()
        restarted.wait_until_registered()
        time.sleep(2)
        restarted.stop()
        self.assertEqual(calls, ["stable-batch"])
        self.assertEqual(self.feed_calls, 1)

    def test_control_cancels_callback_and_unknown_is_not_resent(self):
        entered = threading.Event()
        cancelled = threading.Event()
        calls = []

        def push(delivery):
            calls.append(delivery.batch_id)
            entered.set()
            while not delivery.cancelled:
                time.sleep(0.01)
            cancelled.set()
            return DeliveryResult.unknown()

        client = self.client(push).start()
        self.assertTrue(entered.wait(8))
        self.disabled.set()
        self.assertTrue(cancelled.wait(4))
        client.stop()
        state = json.loads((Path(self.directory.name) / "state.json").read_text())
        self.assertEqual(state["delivery"]["phase"], "unknown")
        self.disabled.clear()
        restarted = self.client(push).start()
        restarted.wait_until_registered()
        time.sleep(2)
        restarted.stop()
        self.assertEqual(calls, ["stable-batch"])

    def test_unknown_consumer_state_is_reported_without_another_pull(self):
        calls = []

        def push(delivery):
            calls.append(delivery.batch_id)
            return DeliveryResult.unknown()

        client = self.client(push).start()
        self.assertTrue(self.reported_unknown.wait(8))
        client.stop()
        self.assertEqual(calls, ["stable-batch"])
        self.assertEqual(self.feed_calls, 1)

    def test_lost_feed_response_recovers_without_another_post(self):
        self.lose_post_response = True
        delivered = threading.Event()
        calls = []

        def push(delivery):
            calls.append(delivery.batch_id)
            delivered.set()
            return DeliveryResult.accepted("recovered")

        client = self.client(push).start()
        self.assertTrue(delivered.wait(12))
        client.stop()
        self.assertEqual(self.feed_calls, 1)
        self.assertEqual(calls, ["stable-batch"])


if __name__ == "__main__":
    unittest.main()
