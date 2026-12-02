'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const { ROOT, SUFFIX, goBuild, sdk, waitFor } = require('./fixture-runtime.cjs');

function processAlive(pid) {
  try {
    process.kill(pid, 0);
    return true;
  } catch (error) {
    if (error.code === 'ESRCH') return false;
    if (error.code === 'EPERM') return true;
    throw error;
  }
}

function processRecord(stateDir) {
  const record = {};
  for (const kind of ['worker', 'launcher']) {
    try {
      const raw = fs.readFileSync(path.join(stateDir, kind + '.pid'), 'utf8').trim();
      if (!/^[1-9][0-9]*$/.test(raw)) return undefined;
      const pid = Number(raw);
      assert.ok(Number.isSafeInteger(pid) && pid > 1 && pid !== process.pid && pid !== process.ppid,
        'fixture recorded an invalid owned PID');
      record[kind] = pid;
    } catch (error) {
      if (error.code === 'ENOENT') return undefined;
      throw error;
    }
  }
  assert.notEqual(record.worker, record.launcher, 'worker must be a real launcher child');
  return record;
}

function lockAvailable(worker, stateDir) {
  const result = spawnSync(worker, ['--probe-lock', stateDir], {
    encoding: 'utf8', timeout: 5000, windowsHide: true,
  });
  assert.ok(result.status === 0 || result.status === 1,
    'independent runtime lock probe failed: ' + (result.error?.message || result.stderr));
  return result.status === 0;
}

function bounded(promise, message, timeout = 10000) {
  let timer;
  return Promise.race([
    promise,
    new Promise((resolve, reject) => { timer = setTimeout(() => reject(new Error(message)), timeout); }),
  ]).finally(() => clearTimeout(timer));
}

async function forcedStopFixture(t) {
  const work = fs.mkdtempSync(path.join(os.tmpdir(), 'eigenflux-node-forced-stop-'));
  const launcher = path.join(work, 'eigenflux-sdk-launcher' + SUFFIX);
  const worker = path.join(work, 'eigenflux-sdk-runtime' + SUFFIX);
  const installed = process.env.EIGENFLUX_SDK_NODE_PACKAGE;
  const packageRoot = installed ? path.resolve(installed) : path.join(ROOT, 'typescript');
  const version = JSON.parse(fs.readFileSync(path.join(packageRoot, 'package.json'), 'utf8')).version;
  const clients = [];
  const directories = [path.join(work, 'first-state'), path.join(work, 'second-state')];
  const records = [];
  t.after(async () => {
    try {
      await Promise.allSettled(clients.map((client) => bounded(client.stop(50), 'fixture stop cleanup timed out')));
      for (const directory of directories) {
        const record = processRecord(directory);
        if (record) records.push(record);
      }
      // A failed regression must not leave its intentionally uncooperative worker behind.
      const pids = new Set(records.flatMap((record) => [record.worker, record.launcher]));
      for (const pid of pids) {
        if (processAlive(pid)) {
          try { process.kill(pid, 'SIGKILL'); } catch (error) { if (error.code !== 'ESRCH') throw error; }
        }
      }
      await Promise.all([...pids].map((pid) => waitFor(() => !processAlive(pid), 'fixture process survived cleanup: ' + pid, 10000)));
    } finally {
      fs.rmSync(work, { recursive: true, force: true, maxRetries: 10, retryDelay: 100 });
    }
  });

  if (installed) {
    // Exercise the installed artifact's actual launcher, including its OS process containment.
    fs.copyFileSync(path.join(packageRoot, 'bin', 'eigenflux-sdk-launcher' + SUFFIX), launcher);
    if (process.platform !== 'win32') fs.chmodSync(launcher, 0o700);
  } else {
    goBuild(launcher, './cmd/eigenflux-sdk-launcher',
      '-X github.com/phronesis-io/eigenflux-sdk/internal/core.Version=' + version);
  }
  goBuild(worker, './typescript/test/testdata/stalled-worker', '-X main.version=' + version);

  async function start(stateDir) {
    const client = new sdk.Client({
      baseUrl: 'http://127.0.0.1:1', appCredential: 'isolated-forced-stop-fixture',
      externalAgentId: 'forced-stop-fixture', runtimeName: 'forced-stop-fixture', runtimeVersion: '1.0.0',
      stateDir, runtimePath: launcher, autoUpdate: false,
      pushToAgent: async () => { throw new Error('IPC-only fixture must not request business callbacks'); },
    });
    clients.push(client);
    client.start();
    await client.waitUntilRegistered(15000);
    assert.equal(client.coreVersion, version, 'real launcher must accept the fixture worker version');
    const record = await waitFor(() => processRecord(stateDir), 'fixture did not record its owned processes');
    records.push(record);
    assert.ok(processAlive(record.launcher), 'real launcher was not alive before forced stop');
    assert.ok(processAlive(record.worker), 'worker was not alive before forced stop');
    assert.equal(lockAvailable(worker, stateDir), false, 'worker did not hold its runtime lock before forced stop');
    return { client, stateDir, ...record };
  }

  async function stop(instance) {
    const started = Date.now();
    await bounded(instance.client.stop(50), 'SDK stop did not complete');
    assert.ok(Date.now() - started < 5000, 'SDK did not force the stalled worker to stop within its timeout');
    await assertStopped(instance);
  }

  async function assertStopped(instance) {
    await waitFor(() => !processAlive(instance.worker), 'SDK stop left worker PID alive: ' + instance.worker, 10000)
      .catch((error) => {
        error.message += '; runtime.lock held=' + !lockAvailable(worker, instance.stateDir);
        throw error;
      });
    await waitFor(() => !processAlive(instance.launcher), 'SDK stop left launcher PID alive: ' + instance.launcher, 10000);
    await waitFor(() => lockAvailable(worker, instance.stateDir), 'SDK stop did not release the independent runtime lock', 10000);
  }

  function assertIndependent(instance) {
    assert.ok(processAlive(instance.worker), 'stopping another SDK killed the independent worker');
    assert.ok(processAlive(instance.launcher), 'stopping another SDK killed the independent launcher');
    assert.equal(lockAvailable(worker, instance.stateDir), false, 'stopping another SDK released the independent worker lock');
    assert.ok(processAlive(process.pid), 'stopping an SDK affected its host process');
  }

  return { directories, start, stop, assertStopped, assertIndependent };
}

test('forced stop terminates the real launcher worker, releases its lock and isolates other SDK instances', { timeout: 240000 }, async (t) => {
  const { directories, start, stop, assertIndependent } = await forcedStopFixture(t);
  const first = await start(directories[0]);
  const second = await start(directories[1]);
  assert.notEqual(first.worker, second.worker);
  assert.notEqual(first.launcher, second.launcher);
  await stop(first);
  assertIndependent(second);

  const restarted = await start(first.stateDir);
  assert.notEqual(restarted.worker, first.worker, 'same state directory did not start a fresh worker');
  assert.notEqual(restarted.launcher, first.launcher, 'same state directory did not start a fresh launcher');
  await stop(restarted);
  assertIndependent(second);
  await stop(second);
});

test('stop after an externally killed launcher reaps its worker, releases its lock and permits restart', { timeout: 240000 }, async (t) => {
  const { directories, start, stop, assertStopped, assertIndependent } = await forcedStopFixture(t);
  const first = await start(directories[0]);
  const second = await start(directories[1]);

  process.kill(first.launcher, 'SIGKILL');
  await bounded(first.client.waitUntilStopped(), 'externally killed launcher did not close');
  await bounded(first.client.stop(200), 'stop after launcher exit did not complete');
  await assertStopped(first);
  assertIndependent(second);

  const restarted = await start(first.stateDir);
  assert.notEqual(restarted.worker, first.worker, 'same state directory did not start a fresh worker');
  assert.notEqual(restarted.launcher, first.launcher, 'same state directory did not start a fresh launcher');
  await stop(restarted);
  assertIndependent(second);
  await stop(second);
});

test('launcher exit before the stop deadline still reaps its worker, releases its lock and permits restart', { timeout: 240000 }, async (t) => {
  const { directories, start, stop, assertStopped, assertIndependent } = await forcedStopFixture(t);
  const first = await start(directories[0]);
  const second = await start(directories[1]);

  const timeout = 1000;
  const started = Date.now();
  const stopping = first.client.stop(timeout);
  // Kill only the launcher; its uncooperative worker must be contained by the SDK.
  process.kill(first.launcher, 'SIGKILL');
  assert.ok(Date.now() - started < timeout, 'launcher was not killed before the forced-stop deadline');
  await bounded(stopping, 'stop did not complete after external launcher exit');
  await assertStopped(first);
  assertIndependent(second);

  const restarted = await start(first.stateDir);
  assert.notEqual(restarted.worker, first.worker, 'same state directory did not start a fresh worker');
  assert.notEqual(restarted.launcher, first.launcher, 'same state directory did not start a fresh launcher');
  await stop(restarted);
  assertIndependent(second);
  await stop(second);
});
