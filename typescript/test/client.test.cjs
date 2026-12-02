"use strict";

const assert = require("node:assert/strict");
const { beforeEach, afterEach, test } = require("node:test");
const { EventEmitter } = require("node:events");
const { PassThrough, Writable } = require("node:stream");
const { setImmediate: turn, setTimeout: delay } = require("node:timers/promises");
const { inspect } = require("node:util");
const childProcess = require("node:child_process");
const { Client, DeliveryResult } = require("../dist/index.js");

const PRIVATE_ERROR = "private-context-must-not-escape";
const CREDENTIAL = "test-application-credential";
const originalSpawn = childProcess.spawn;
let runtimes;
let clients;
let optionsForRuntime;

class Runtime extends EventEmitter {
  constructor(options = {}) {
    super();
    this.options = options;
    this.messages = [];
    this.stdout = new PassThrough();
    this.stderr = new PassThrough();
    this.kills = 0;
    this.closed = false;
    this.stdin = new Writable({
      write: (bytes, _encoding, callback) => {
        const packet = JSON.parse(bytes.toString("utf8"));
        this.messages.push(packet);
        setImmediate(() => {
          callback();
          if (packet.type === "start") {
            if (options.startError) {
              this.emit("error", new Error(PRIVATE_ERROR));
              this.close();
            } else if (!options.noReady) {
              this.packet({ type: "ready", data: { version: "0.1.3" } });
              this.packet({ type: "status", data: { state: "started", reason: "" } });
            }
          }
          if (packet.type === "stop" && !options.ignoreStop) this.close();
        });
      },
    });
  }
  packet(packet) {
    this.stdout.write(JSON.stringify(packet) + "\n");
  }
  request(type, id, extra = {}) {
    this.packet({
      type, id,
      data: {
        deadline_at: Date.now() + 10_000,
        ...(type.startsWith("delivery.") ? {
          batch_id: "batch-1", sequence: 1, agent_id: "9007199254740993123",
          feed: { schema_version: "1", items: [{ item_id: "9007199254740993124", summary: "你好" }] },
        } : {}),
        ...extra,
      },
    });
  }
  response(id) {
    return this.messages.find((packet) => packet.type === "response" && packet.id === id);
  }
  kill() {
    this.kills++;
    setImmediate(() => this.close());
    return true;
  }
  close() {
    if (this.closed) return;
    this.closed = true;
    this.stdout.end();
    this.stderr.end();
    this.emit("close", 0);
  }
}

beforeEach(() => {
  runtimes = [];
  clients = [];
  optionsForRuntime = {};
  childProcess.spawn = (binary, args, options) => {
    const runtime = new Runtime(optionsForRuntime);
    runtime.spawnArguments = { binary, args, options };
    runtimes.push(runtime);
    return runtime;
  };
});
afterEach(async () => {
  for (const client of clients) await client.stop(20);
  childProcess.spawn = originalSpawn;
});

function create(options = {}) {
  const client = new Client({
    baseUrl: "https://api.example.invalid", appCredential: CREDENTIAL,
    externalAgentId: "external-agent", runtimeName: "test-agent", runtimeVersion: "1.0.0",
    stateDir: "./test-state", pushToAgent: () => DeliveryResult.accepted("durable-receipt"),
    ...options,
  });
  clients.push(client);
  return client;
}
async function started(options = {}) {
  const client = create(options).start();
  await client.waitUntilReady();
  await client.waitUntilRegistered();
  return { client, runtime: runtimes.at(-1) };
}
async function until(predicate) {
  const end = Date.now() + 2_000;
  while (!predicate()) {
    if (Date.now() > end) assert.fail("condition was not reached");
    await turn();
  }
}
function deferred() {
  let resolve;
  const promise = new Promise((done) => { resolve = done; });
  return { promise, resolve };
}
function assertOwnedGroupSignals(signals, runtime) {
  assert(signals.length > 0, "the owned process group must be cleaned");
  for (const signal of signals) assert.deepEqual(signal, [-runtime.pid, "SIGKILL"]);
}
function assertFixedStopError(error) {
  assert.equal(error.message, "SDK runtime could not be stopped");
  assert(!inspect(error, { depth: 10, showHidden: true }).includes(PRIVATE_ERROR));
  return true;
}

test("configuration is sent only through stdin and launcher ready versions may change", async () => {
  const { client, runtime } = await started({ autoUpdate: false, feedPollIntervalSeconds: 600 });
  const config = runtime.messages[0].config;
  assert.equal(config.app_credential, CREDENTIAL);
  assert.equal(config.feed_poll_interval_seconds, 600);
  assert.equal(config.auto_update, false);
  assert.equal(config.context_provider, false);
  assert.match(runtime.spawnArguments.binary, /bin[/\\]eigenflux-sdk-launcher(?:\.exe)?$/);
  assert.deepEqual(runtime.spawnArguments.args, []);
  assert.equal(runtime.spawnArguments.options.windowsHide, true);
  assert(!JSON.stringify(runtime.spawnArguments).includes(CREDENTIAL));
  assert.equal(client.coreVersion, "0.1.3");
  runtime.packet({ type: "ready", data: { version: "0.1.4-future" } });
  await client.waitUntilReady();
  assert.equal(client.coreVersion, "0.1.4-future");
  assert.equal(client.lastStatus, "started");
});

test("JSON and console inspection do not reveal credentials or host callbacks", () => {
  const client = create({ contextProvider: () => ({ summary: PRIVATE_ERROR }) });
  for (const output of [JSON.stringify(client), inspect(client, { depth: 10 }), inspect(client, { showHidden: true })]) {
    assert(!output.includes(CREDENTIAL));
    assert(!output.includes(PRIVATE_ERROR));
    assert(output.includes("not_started"));
  }
});

test("async callbacks preserve structured Feed and exact string identifiers", async () => {
  let delivery;
  let context;
  const { runtime } = await started({
    contextProvider: async (input) => { context = input; return { summary: "private matching focus" }; },
    pushToAgent: async (input) => { delivery = input; return DeliveryResult.accepted("persisted"); },
  });
  runtime.request("context.request", "context-1");
  runtime.request("delivery.request", "delivery-1");
  await until(() => runtime.response("context-1") && runtime.response("delivery-1"));
  assert.equal(context.cancelled, false);
  assert.equal(context.signal.aborted, false);
  assert.equal(delivery.agentId, "9007199254740993123");
  assert.equal(delivery.items[0].item_id, "9007199254740993124");
  assert.equal(delivery.feed.schema_version, "1");
  assert.equal(delivery.items[0].summary, "你好");
  assert.equal(delivery.batchId, "batch-1");
  assert.equal(delivery.sequence, 1);
  assert.equal(delivery.cancelled, false);
  assert.deepEqual(runtime.response("context-1").data, { summary: "private matching focus" });
  assert.deepEqual(runtime.response("delivery-1").data, { status: "accepted", receipt: "persisted", retry_after_seconds: 0 });
});

test("unknown resolution stays unknown without a resolver and permits explicit notAccepted", async () => {
  const { runtime } = await started();
  runtime.request("delivery.status", "unresolved");
  await until(() => runtime.response("unresolved"));
  assert.equal(runtime.response("unresolved").data.status, "unknown");
  const resolved = await started({ deliveryStatus: async () => DeliveryResult.notAccepted() });
  resolved.runtime.request("delivery.status", "negative-proof");
  await until(() => resolved.runtime.response("negative-proof"));
  assert.equal(resolved.runtime.response("negative-proof").data.status, "not_accepted");
});

test("callback exceptions and invalid outcomes return fixed errors without private details", async () => {
  const cases = [
    () => { throw new Error(PRIVATE_ERROR); },
    () => ({ status: "accepted", receipt: "not-a-DeliveryResult" }),
    () => DeliveryResult.accepted("x".repeat(1025)),
    () => DeliveryResult.busy(Number.NaN),
    () => DeliveryResult.notAccepted(),
  ];
  for (const callback of cases) {
    const { runtime } = await started({ pushToAgent: callback });
    runtime.request("delivery.request", "invalid");
    await until(() => runtime.response("invalid"));
    assert.deepEqual(runtime.response("invalid"), { type: "response", id: "invalid", error: "host_callback_failed" });
    assert(!JSON.stringify(runtime.messages).includes(PRIVATE_ERROR));
  }
  const { runtime } = await started({ deliveryStatus: () => DeliveryResult.busy() });
  runtime.request("delivery.status", "invalid-resolver");
  await until(() => runtime.response("invalid-resolver"));
  assert.equal(runtime.response("invalid-resolver").error, "host_callback_failed");
});

test("context callback requires exactly one supported field and serializable data", async () => {
  const cyclic = {}; cyclic.self = cyclic;
  const cases = [
    [() => undefined, "host_callback_failed"],
    [() => ({ summary: "s", fields: {} }), "host_callback_failed"],
    [() => ({ fields: [] }), "host_callback_failed"],
    [() => ({ other: "unexpected" }), "host_callback_failed"],
    [() => ({ fields: cyclic }), "invalid_callback_response"],
    [() => ({ fields: { value: 1n } }), "invalid_callback_response"],
    [() => ({ fields: { value: Number.NaN } }), "invalid_callback_response"],
    [() => ({ fields: { value: Number.POSITIVE_INFINITY } }), "invalid_callback_response"],
    [() => ({ fields: { value: undefined } }), "invalid_callback_response"],
    [() => ({ fields: { value: () => PRIVATE_ERROR } }), "invalid_callback_response"],
  ];
  for (const [provider, error] of cases) {
    const { runtime } = await started({ contextProvider: provider });
    runtime.request("context.request", "invalid-context");
    await until(() => runtime.response("invalid-context"));
    assert.equal(runtime.response("invalid-context").error, error);
  }
});

test("cancellation reaches the host without discarding an authoritative durable receipt", async () => {
  const pending = deferred();
  let delivery;
  const { runtime } = await started({ pushToAgent: (value) => { delivery = value; return pending.promise; } });
  runtime.request("delivery.request", "cancelled");
  await until(() => delivery);
  runtime.packet({ type: "cancel", id: "cancelled" });
  assert.equal(delivery.signal.aborted, true);
  assert.equal(delivery.cancelled, true);
  pending.resolve(DeliveryResult.accepted("already-durable"));
  await until(() => runtime.response("cancelled"));
  assert.equal(runtime.response("cancelled").data.receipt, "already-durable");
});

test("deadline expiry aborts async callbacks while IPC and registration remain responsive", async () => {
  const pending = deferred();
  let delivery;
  const { client, runtime } = await started({ pushToAgent: (value) => { delivery = value; return pending.promise; } });
  runtime.request("delivery.request", "deadline", { deadline_at: Date.now() + 35 });
  await until(() => delivery);
  await delay(60);
  assert.equal(delivery.cancelled, true);
  assert.equal(delivery.signal.aborted, true);
  await client.waitUntilRegistered(20);
  runtime.packet({ type: "status", data: { state: "controlled", reason: "revoked" } });
  assert.equal(client.lastStatus, "controlled");
  pending.resolve(DeliveryResult.unknown());
  await until(() => runtime.response("deadline"));
  let calls = 0;
  const expired = await started({ pushToAgent: () => { calls++; return DeliveryResult.accepted(); } });
  expired.runtime.request("delivery.request", "expired", { deadline_at: Date.now() - 1 });
  await until(() => expired.runtime.response("expired"));
  assert.equal(calls, 0);
  assert.equal(expired.runtime.response("expired").error, "host_callback_failed");
});

test("two in-flight callbacks are bounded and cancellation does not free a running host callback", async () => {
  const first = deferred();
  const provider = deferred();
  let deliveries = 0;
  const { runtime } = await started({
    pushToAgent: () => { deliveries++; return deliveries === 1 ? first.promise : DeliveryResult.accepted("later"); },
    contextProvider: () => provider.promise,
  });
  runtime.request("delivery.request", "one");
  runtime.request("context.request", "two");
  runtime.request("delivery.request", "three");
  await until(() => runtime.response("three"));
  assert.equal(runtime.response("three").data.status, "busy");
  runtime.packet({ type: "cancel", id: "one" });
  runtime.request("delivery.request", "four");
  await until(() => runtime.response("four"));
  assert.equal(runtime.response("four").data.status, "busy");
  assert.equal(deliveries, 1);
  first.resolve(DeliveryResult.unknown());
  await until(() => runtime.response("one"));
  await turn();
  runtime.request("delivery.request", "five");
  await until(() => runtime.response("five"));
  assert.equal(runtime.response("five").data.receipt, "later");
  provider.resolve({ summary: "resolved" });
});

test("a blocked status callback does not block delivery or create a status callback queue", async () => {
  const status = deferred();
  let statusCalls = 0;
  const { runtime } = await started({ onStatus: () => { statusCalls++; return status.promise; } });
  for (let i = 0; i < 25; i++) runtime.packet({ type: "status", data: { state: "controlled", reason: "" } });
  runtime.request("delivery.request", "independent");
  await until(() => runtime.response("independent"));
  assert.equal(statusCalls, 1);
  assert.equal(runtime.response("independent").data.status, "accepted");
  status.resolve();
});

test("stop is idempotent, cancels host work and prevents restarting the same Client", async () => {
  const host = deferred();
  let delivery;
  const { client, runtime } = await started({ pushToAgent: (value) => { delivery = value; return host.promise; } });
  runtime.request("delivery.request", "stopping");
  await until(() => delivery);
  const first = client.stop();
  const second = client.stop();
  assert.equal(first, second);
  assert.equal(delivery.cancelled, true);
  await first;
  assert.equal(runtime.messages.filter((packet) => packet.type === "stop").length, 1);
  await client.stop();
  assert.throws(() => client.start(), /already started/);
  await assert.rejects(client.waitUntilReady(), /runtime exited/);
  host.resolve(DeliveryResult.unknown());
});

test("stop kills an unresponsive owned launcher after the caller's timeout", async () => {
  optionsForRuntime = { ignoreStop: true };
  const { client, runtime } = await started();
  await client.stop(10);
  assert.equal(runtime.kills, 1);
  assert.equal(runtime.closed, true);
});

test("forced stop targets the isolated owned process group on POSIX", async () => {
  optionsForRuntime = { ignoreStop: true };
  const { client, runtime } = await started();
  runtime.pid = 2_000_000_001;
  assert.equal(runtime.spawnArguments.options.detached, process.platform !== "win32");
  const originalKill = process.kill;
  const signals = [];
  process.kill = (pid, signal) => {
    signals.push([pid, signal]);
    setImmediate(() => runtime.close());
    return true;
  };
  try {
    await client.stop(10);
    if (process.platform === "win32") {
      assert.equal(runtime.kills, 1);
      assert.deepEqual(signals, []);
    } else {
      assert.equal(runtime.kills, 0);
      assertOwnedGroupSignals(signals, runtime);
    }
  } finally { process.kill = originalKill; }
});

test("readiness failure cleans the same owned process scope", async () => {
  optionsForRuntime = { noReady: true };
  const client = create().start();
  const runtime = runtimes.at(-1);
  runtime.pid = 2_000_000_002;
  const originalKill = process.kill;
  const signals = [];
  process.kill = (pid, signal) => {
    signals.push([pid, signal]);
    setImmediate(() => runtime.close());
    return true;
  };
  try {
    await assert.rejects(client.waitUntilReady(10));
    await client.waitUntilStopped();
    if (process.platform === "win32") assert.equal(runtime.kills, 1);
    else assertOwnedGroupSignals(signals, runtime);
  } finally { process.kill = originalKill; }
});

test("a revoked POSIX group is not signalled again on launcher close", { skip: process.platform === "win32" }, async () => {
  for (const result of ["killed", "absent"]) {
    optionsForRuntime = { ignoreStop: true };
    const { client, runtime } = await started();
    runtime.pid = 2_000_000_010;
    const originalKill = process.kill;
    const signals = [];
    process.kill = (pid, signal) => {
      signals.push([pid, signal]);
      // Darwin may report EPERM for a group containing only exiting members.
      if (signals.length > 1) throw Object.assign(new Error(PRIVATE_ERROR), { code: "EPERM" });
      setImmediate(() => runtime.close());
      if (result === "absent") throw Object.assign(new Error("absent"), { code: "ESRCH" });
      return true;
    };
    try {
      await client.stop(10);
      await client.stop(10);
      assert.deepEqual(signals, [[-runtime.pid, "SIGKILL"]]);
      assert.equal(client.lastReason, "");
    } finally { process.kill = originalKill; }
  }
});

test("unexpected launcher close cleans its owned POSIX group before a later stop", { skip: process.platform === "win32" }, async () => {
  const { client, runtime } = await started();
  runtime.pid = 2_000_000_004;
  const originalKill = process.kill;
  const signals = [];
  let groupAlive = true;
  process.kill = (pid, signal) => {
    signals.push([pid, signal]);
    groupAlive = false;
    return true;
  };
  try {
    const closed = client.waitUntilStopped();
    runtime.close();
    await closed;
    await client.stop(10);
    assert.equal(groupAlive, false, "launcher close must not leave its workers alive");
    assertOwnedGroupSignals(signals, runtime);
    assert.equal(runtime.kills, 0);
    assert.equal(client.lastReason, "runtime_exited");
  } finally { process.kill = originalKill; }
});

test("launcher close during stop cleans its POSIX group before the stop timer is cancelled", { skip: process.platform === "win32" }, async () => {
  optionsForRuntime = { ignoreStop: true };
  const { client, runtime } = await started();
  runtime.pid = 2_000_000_005;
  const originalKill = process.kill;
  const signals = [];
  let groupAlive = true;
  process.kill = (pid, signal) => {
    signals.push([pid, signal]);
    groupAlive = false;
    return true;
  };
  try {
    const stopping = client.stop(20);
    runtime.close();
    await stopping;
    assert.equal(groupAlive, false, "successful stop must clean workers even when the launcher exits first");
    assertOwnedGroupSignals(signals, runtime);
    const signalsAtClose = signals.length;
    await delay(35);
    assert.equal(signals.length, signalsAtClose, "a completed stop must not leave its timeout active");
    assert.equal(runtime.kills, 0);
  } finally { process.kill = originalKill; }
});

test("denied POSIX cleanup on launcher close rejects both pending and later stops without private details", { skip: process.platform === "win32" }, async () => {
  for (const stopBeforeClose of [false, true]) {
    optionsForRuntime = { ignoreStop: true };
    const { client, runtime } = await started();
    runtime.pid = stopBeforeClose ? 2_000_000_006 : 2_000_000_007;
    const originalKill = process.kill;
    const signals = [];
    process.kill = (pid, signal) => {
      signals.push([pid, signal]);
      throw Object.assign(new Error(PRIVATE_ERROR), { code: "EPERM" });
    };
    try {
      const stopping = stopBeforeClose ? client.stop(1_000) : undefined;
      const closed = client.waitUntilStopped();
      runtime.close();
      await closed;
      await assert.rejects(stopping ?? client.stop(10), assertFixedStopError);
      await assert.rejects(client.stop(10), assertFixedStopError);
      assert.equal(client.lastStatus, "stopped");
      assert.equal(client.lastReason, "runtime_cleanup_failed");
      assertOwnedGroupSignals(signals, runtime);
      assert.equal(runtime.kills, 0);
      assert(!inspect(client, { depth: 10, showHidden: true }).includes(PRIVATE_ERROR));
      assert(!JSON.stringify(runtime.messages).includes(PRIVATE_ERROR));
      await client.waitUntilStopped();
    } finally {
      runtime.close();
      process.kill = originalKill;
      clients.splice(clients.indexOf(client), 1);
    }
  }
});

test("Windows launcher close relies on its Job Object without sending extra process kills", async () => {
  const platform = Object.getOwnPropertyDescriptor(process, "platform");
  const originalKill = process.kill;
  const signals = [];
  Object.defineProperty(process, "platform", { ...platform, value: "win32" });
  process.kill = (pid, signal) => { signals.push([pid, signal]); return true; };
  try {
    for (const stopBeforeClose of [false, true]) {
      optionsForRuntime = { ignoreStop: true };
      const { client, runtime } = await started();
      runtime.pid = stopBeforeClose ? 2_000_000_008 : 2_000_000_009;
      assert.equal(runtime.spawnArguments.options.detached, false);
      const stopping = stopBeforeClose ? client.stop(20) : undefined;
      runtime.close();
      await client.waitUntilStopped();
      await (stopping ?? client.stop(10));
      await delay(35);
      assert.equal(runtime.kills, 0, "a closed launcher already releases its kill-on-close Job Object");
      assert.deepEqual(signals, []);
    }
  } finally {
    process.kill = originalKill;
    Object.defineProperty(process, "platform", platform);
  }
});

test("a denied forced cleanup rejects stop with a fixed error", async () => {
  optionsForRuntime = { ignoreStop: true };
  const { client, runtime } = await started();
  runtime.pid = 2_000_000_003;
  const originalKill = process.kill;
  const deny = () => { throw Object.assign(new Error(PRIVATE_ERROR), { code: "EPERM" }); };
  if (process.platform === "win32") runtime.kill = deny;
  else process.kill = deny;
  try {
    await assert.rejects(client.stop(10), (error) => {
      assert.equal(error.message, "SDK runtime could not be stopped");
      assert(!error.message.includes(PRIVATE_ERROR));
      return true;
    });
  } finally {
    runtime.close();
    process.kill = originalKill;
    clients.splice(clients.indexOf(client), 1);
  }
});

test("synchronous abort listeners reenter the same stop operation without duplicate commands", async () => {
  const host = deferred();
  let delivery;
  let reentrantStop;
  const { client, runtime } = await started({
    pushToAgent: (value) => {
      delivery = value;
      value.signal.addEventListener("abort", () => { reentrantStop = client.stop(0); }, { once: true });
      return host.promise;
    },
  });
  runtime.request("delivery.request", "reentrant-stop");
  await until(() => delivery);
  const stopped = client.stop(100);
  assert.equal(reentrantStop, stopped);
  await stopped;
  assert.equal(runtime.messages.filter((packet) => packet.type === "stop").length, 1);
  assert.equal(runtime.kills, 0, "the reentrant timeout must not replace the original stop timer");
  host.resolve(DeliveryResult.unknown());
});

test("waitUntilStopped observes actual close for normal stop, startup failure and unexpected exit", async () => {
  const notStarted = create();
  await assert.rejects(notStarted.waitUntilStopped(), /not started/);
  const normal = await started();
  const stopped = normal.client.waitUntilStopped();
  await normal.client.stop();
  await stopped;
  assert.equal(normal.client.lastStatus, "stopped");
  await normal.client.waitUntilStopped();

  optionsForRuntime = { startError: true };
  const failed = create().start();
  await failed.waitUntilStopped();
  assert.equal(failed.lastReason, "runtime_start_failed");
  optionsForRuntime = {};
  const exited = await started();
  const closed = exited.client.waitUntilStopped();
  exited.runtime.close();
  await closed;
  assert.equal(exited.client.lastReason, "runtime_exited");

  const protocol = await started();
  let resolved = false;
  const actualClose = protocol.client.waitUntilStopped().then(() => { resolved = true; });
  protocol.runtime.stdout.write("invalid-json\n");
  await Promise.resolve();
  assert.equal(resolved, false, "a protocol failure is not yet an OS process close");
  await actualClose;
  assert.equal(protocol.runtime.closed, true);
});

test("startup errors and raw stderr are not exposed, and readiness timeout kills the launcher", async () => {
  optionsForRuntime = { startError: true };
  const failed = create().start();
  await assert.rejects(failed.waitUntilReady(), (error) => !error.message.includes(PRIVATE_ERROR));
  assert.equal(failed.lastReason, "runtime_start_failed");
  optionsForRuntime = { noReady: true };
  const waiting = create().start();
  const runtime = runtimes.at(-1);
  runtime.stderr.write(PRIVATE_ERROR);
  await assert.rejects(waiting.waitUntilReady(20), /did not become ready/);
  await until(() => runtime.closed);
  assert.equal(runtime.kills, 1);
  assert.equal(waiting.lastReason, "runtime_ready_timeout");
  assert(!inspect(waiting, { depth: 10 }).includes(PRIVATE_ERROR));
});

test("unexpected exit cancels in-flight callbacks and rejects existing waiters", async () => {
  optionsForRuntime = { noReady: true };
  const client = create().start();
  const runtime = runtimes.at(-1);
  const ready = client.waitUntilReady();
  runtime.close();
  await assert.rejects(ready, /runtime exited/);
  assert.equal(client.lastReason, "runtime_exited");
});

test("fragmented UTF-8 packets are decoded without altering Feed content", async () => {
  let value;
  const { runtime } = await started({ pushToAgent: (delivery) => { value = delivery.items[0].summary; return DeliveryResult.accepted(); } });
  const packet = {
    type: "delivery.request", id: "unicode",
    data: { batch_id: "b", sequence: 1, agent_id: "1", deadline_at: Date.now() + 10_000,
      feed: { items: [{ summary: "新信息" }] } },
  };
  const bytes = Buffer.from(JSON.stringify(packet) + "\n");
  const split = bytes.indexOf(Buffer.from("新")) + 1;
  runtime.stdout.write(bytes.subarray(0, split));
  runtime.stdout.write(bytes.subarray(split));
  await until(() => runtime.response("unicode"));
  assert.equal(value, "新信息");
});

test("malformed, duplicate and oversized IPC fail closed with fixed diagnostics", async () => {
  for (const bytes of [Buffer.from(PRIVATE_ERROR + "\n"), Buffer.from([0xff, 10]), Buffer.alloc(1 << 20, 120)]) {
    const { client, runtime } = await started();
    runtime.stdout.write(bytes);
    await until(() => runtime.closed);
    assert.equal(client.lastReason, "invalid_runtime_protocol");
    assert(!client.lastReason.includes(PRIVATE_ERROR));
  }
  const host = deferred();
  const { client, runtime } = await started({ pushToAgent: () => host.promise });
  runtime.request("delivery.request", "duplicate");
  runtime.request("delivery.request", "duplicate");
  await until(() => runtime.closed);
  assert.equal(client.lastReason, "invalid_runtime_protocol");
  host.resolve(DeliveryResult.unknown());
});

test("unsafe numeric sequence values are not delivered to the host", async () => {
  let calls = 0;
  const { runtime } = await started({ pushToAgent: () => { calls++; return DeliveryResult.accepted(); } });
  runtime.request("delivery.request", "unsafe", { sequence: Number.MAX_SAFE_INTEGER + 1 });
  await until(() => runtime.response("unsafe"));
  assert.equal(runtime.response("unsafe").error, "host_callback_failed");
  assert.equal(calls, 0);
});
