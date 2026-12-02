"""Process lifecycle and callbacks only; business decisions remain in Go."""

from __future__ import annotations

import json
import os
from pathlib import Path
import subprocess
import threading
import time
from dataclasses import dataclass, field
from typing import Any, Callable


@dataclass(frozen=True)
class DeliveryResult:
    status: str
    receipt: str = ""
    retry_after_seconds: int = 0

    @classmethod
    def accepted(cls, receipt: str = "") -> "DeliveryResult":
        return cls("accepted", receipt=receipt)

    @classmethod
    def busy(cls, retry_after_seconds: int = 5) -> "DeliveryResult":
        """Use only when the consumer definitely did not accept this delivery."""
        return cls("busy", retry_after_seconds=retry_after_seconds)

    @classmethod
    def unknown(cls) -> "DeliveryResult":
        return cls("unknown")

    @classmethod
    def not_accepted(cls) -> "DeliveryResult":
        """Resolver-only proof that the prior delivery was not accepted."""
        return cls("not_accepted")


@dataclass(frozen=True)
class FeedDelivery:
    batch_id: str
    sequence: int
    agent_id: str
    feed: dict[str, Any]
    deadline_at: int
    _cancel: threading.Event = field(repr=False, compare=False)

    @property
    def items(self) -> list[dict[str, Any]]:
        return self.feed["items"]

    @property
    def cancelled(self) -> bool:
        return self._cancel.is_set() or time.time() * 1000 >= self.deadline_at


class Client:
    def __init__(
        self,
        *,
        base_url: str,
        app_credential: str,
        external_agent_id: str,
        runtime_name: str,
        runtime_version: str,
        state_dir: str | os.PathLike[str],
        push_to_agent: Callable[[FeedDelivery], DeliveryResult],
        context_provider: Callable[[], dict[str, Any]] | None = None,
        delivery_status: Callable[[FeedDelivery], DeliveryResult] | None = None,
        on_status: Callable[[str, str], None] | None = None,
        feed_poll_interval_seconds: int = 3600,
        runtime_path: str | os.PathLike[str] | None = None,
        auto_update: bool = True,
    ) -> None:
        self._config = {
            "base_url": base_url,
            "app_credential": app_credential,
            "external_agent_id": external_agent_id,
            "runtime_name": runtime_name,
            "runtime_version": runtime_version,
            "state_dir": str(state_dir),
            "feed_poll_interval_seconds": feed_poll_interval_seconds,
            "context_provider": context_provider is not None,
            "auto_update": auto_update,
        }
        binary = "eigenflux-sdk-launcher.exe" if os.name == "nt" else "eigenflux-sdk-launcher"
        self._binary = Path(runtime_path) if runtime_path else Path(__file__).parent / "bin" / binary
        self._push = push_to_agent
        self._provider = context_provider
        self._resolver = delivery_status
        self._on_status = on_status
        self._process: subprocess.Popen[str] | None = None
        self._write_lock = threading.Lock()
        self._jobs_lock = threading.Lock()
        self._jobs: dict[str, threading.Event] = {}
        self._slots = threading.BoundedSemaphore(2)
        self._status_slot = threading.BoundedSemaphore(1)
        self._ready = threading.Event()
        self._registered = threading.Event()
        self._closed = threading.Event()
        self._stderr: list[str] = []
        self.last_status = "not_started"
        self.last_reason = ""

    def start(self) -> "Client":
        if self._process is not None:
            raise RuntimeError("SDK client already started; create a new client to restart")
        if not self._binary.is_file():
            raise RuntimeError("compiled SDK runtime is missing from this package")
        self._process = subprocess.Popen(
            [str(self._binary)],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
            encoding="utf-8",
            bufsize=1,
        )
        self._readers = [threading.Thread(target=self._read, daemon=True, name="eigenflux-sdk-ipc"),
                         threading.Thread(target=self._read_errors, daemon=True, name="eigenflux-sdk-errors")]
        for reader in self._readers:
            reader.start()
        self._send({"type": "start", "config": self._config})
        return self

    def _send(self, message: dict[str, Any]) -> None:
        with self._write_lock:
            process = self._process
            if process is None or process.stdin is None or process.poll() is not None:
                return
            try:
                process.stdin.write(json.dumps(message, separators=(",", ":")) + "\n")
                process.stdin.flush()
            except (BrokenPipeError, OSError, ValueError):
                self._closed.set()

    def _read_errors(self) -> None:
        assert self._process and self._process.stderr
        for line in self._process.stderr:
            if sum(map(len, self._stderr)) < 4000:
                self._stderr.append(line.rstrip())

    def _read(self) -> None:
        assert self._process and self._process.stdout
        try:
            for line in self._process.stdout:
                if len(line) > 1 << 20:
                    break
                try:
                    message = json.loads(line)
                except (ValueError, TypeError):
                    continue
                kind = message.get("type")
                if kind == "ready":
                    self._ready.set()
                elif kind == "status":
                    data = message.get("data", {})
                    self.last_status = data.get("state", "")
                    self.last_reason = data.get("reason", "")
                    if self.last_status == "started":
                        self._registered.set()
                    if self._on_status and self._status_slot.acquire(blocking=False):
                        threading.Thread(
                            target=self._status_callback,
                            args=(self.last_status, self.last_reason),
                            daemon=True,
                        ).start()
                elif kind == "cancel":
                    with self._jobs_lock:
                        event = self._jobs.get(message.get("id", ""))
                    if event:
                        event.set()
                elif kind in {"context.request", "delivery.request", "delivery.status"}:
                    self._dispatch(message)
        finally:
            self._closed.set()
            with self._jobs_lock:
                for event in self._jobs.values():
                    event.set()

    def _status_callback(self, state: str, reason: str) -> None:
        try:
            assert self._on_status
            self._on_status(state, reason)
        except Exception:
            pass
        finally:
            self._status_slot.release()

    def _dispatch(self, message: dict[str, Any]) -> None:
        if not self._slots.acquire(blocking=False):
            if message["type"] == "delivery.request":
                self._send({"type": "response", "id": message["id"], "data": {"status": "busy", "retry_after_seconds": 5}})
            else:
                self._send({"type": "response", "id": message["id"], "error": "host_busy"})
            return
        event = threading.Event()
        with self._jobs_lock:
            self._jobs[message["id"]] = event
        threading.Thread(target=self._callback, args=(message, event), daemon=True).start()

    def _callback(self, message: dict[str, Any], event: threading.Event) -> None:
        reply: dict[str, Any] = {"type": "response", "id": message["id"]}
        try:
            data = message.get("data", {})
            if event.is_set() or time.time() * 1000 >= data["deadline_at"]:
                raise RuntimeError("callback cancelled")
            if message["type"] == "context.request":
                if self._provider is None:
                    raise RuntimeError("context provider unavailable")
                result = self._provider()
                if not isinstance(result, dict) or set(result) - {"summary", "fields"}:
                    raise ValueError("context provider must return summary or fields")
                reply["data"] = result
            else:
                delivery = FeedDelivery(
                    batch_id=data["batch_id"], sequence=data["sequence"],
                    agent_id=data["agent_id"], feed=data["feed"],
                    deadline_at=data["deadline_at"], _cancel=event,
                )
                callback = self._push if message["type"] == "delivery.request" else self._resolver
                outcome = callback(delivery) if callback else DeliveryResult.unknown()
                if not isinstance(outcome, DeliveryResult):
                    raise ValueError("callback must return DeliveryResult")
                reply["data"] = {"status": outcome.status, "receipt": outcome.receipt, "retry_after_seconds": outcome.retry_after_seconds}
        except Exception:
            # Host exceptions can contain private context or credentials.
            reply["error"] = "host_callback_failed"
        finally:
            with self._jobs_lock:
                self._jobs.pop(message["id"], None)
            self._slots.release()
        try:
            self._send(reply)
        except (TypeError, ValueError):
            self._send({"type": "response", "id": message["id"], "error": "invalid_callback_response"})

    def _wait_event(self, event: threading.Event, timeout: float) -> None:
        deadline = time.monotonic() + timeout
        while not event.wait(0.05):
            if self._closed.is_set():
                raise RuntimeError("SDK runtime exited; inspect last_status and configuration")
            if time.monotonic() >= deadline:
                raise TimeoutError("SDK runtime did not become ready in time")

    def wait_until_ready(self, timeout: float = 10) -> None:
        self._wait_event(self._ready, timeout)

    def wait_until_registered(self, timeout: float = 30) -> None:
        self._wait_event(self._registered, timeout)

    def stop(self, timeout: float = 15) -> None:
        process = self._process
        if process is None:
            return
        with self._jobs_lock:
            for event in self._jobs.values():
                event.set()
        self._send({"type": "stop"})
        try:
            process.wait(timeout=timeout)
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait(timeout=5)
        for reader in self._readers:
            if reader is not threading.current_thread():
                reader.join(timeout=2)
        for stream in (process.stdin, process.stdout, process.stderr):
            if stream:
                stream.close()

    def __enter__(self) -> "Client":
        self.start()
        self.wait_until_ready()
        return self

    def __exit__(self, *_: Any) -> None:
        self.stop()
