'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const crypto = require('node:crypto');
const fs = require('node:fs');
const http = require('node:http');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');
const { ROOT, SUFFIX, RuntimeFixture, delay, deferred, goBuild, sdk, waitFor } = require('./fixture-runtime.cjs');

test('real signed updates wait for callbacks and a failed candidate rolls back to the last healthy core', { timeout: 240000 }, async (t) => {
  const work = fs.mkdtempSync(path.join(os.tmpdir(), 'eigenflux-node-update-'));
  const fixture = await new RuntimeFixture().start();
  const entered = deferred();
  const releaseConsumer = deferred();
  const releaseRequests = [];
  let manifest;
  let candidate;
  let gateManifest = true;
  const releaseServer = http.createServer((request, response) => {
    releaseRequests.push({ url: request.url, authorization: request.headers.authorization });
    const send = async () => {
      if (request.url === '/manifest' && gateManifest) await entered.promise;
      const raw = request.url === '/manifest' ? manifest : candidate;
      response.writeHead(200, { 'content-type': 'application/octet-stream', 'content-length': raw.length });
      response.end(raw);
    };
    void send().catch(() => response.destroy());
  });
  await new Promise((resolve) => releaseServer.listen(0, '127.0.0.1', resolve));
  t.after(async () => {
    releaseConsumer.resolve();
    entered.resolve();
    await fixture.close();
    releaseServer.closeAllConnections();
    await new Promise((resolve) => releaseServer.close(resolve));
    fs.rmSync(work, { recursive: true, force: true });
  });
  const origin = 'http://127.0.0.1:' + releaseServer.address().port;
  const { publicKey, privateKey } = crypto.generateKeyPairSync('ed25519');
  const publicHex = publicKey.export({ type: 'spki', format: 'der' }).subarray(-32).toString('hex');
  const baseline = path.join(work, 'eigenflux-sdk-runtime' + SUFFIX);
  const healthy = path.join(work, 'candidate-healthy' + SUFFIX);
  const launcher = path.join(work, 'eigenflux-sdk-launcher' + SUFFIX);
  for (const [version, binary] of [['0.1.0', baseline], ['0.1.1', healthy]]) {
    goBuild(binary, './cmd/eigenflux-sdk-runtime', '-X github.com/phronesis-io/eigenflux-sdk/internal/core.Version=' + version);
  }
  goBuild(launcher, './cmd/eigenflux-sdk-launcher',
    '-X github.com/phronesis-io/eigenflux-sdk/internal/core.Version=0.1.0 ' +
    '-X github.com/phronesis-io/eigenflux-sdk/internal/supervisor.PublicKeyHex=' + publicHex + ' ' +
    '-X github.com/phronesis-io/eigenflux-sdk/internal/supervisor.ManifestURL=' + origin + '/manifest');
  const target = spawnSync('go', ['env', 'GOOS', 'GOARCH'], { cwd: ROOT, encoding: 'utf8', windowsHide: true });
  assert.equal(target.status, 0);
  const platform = target.stdout.trim().split(/\s+/).join('-');
  function publish(version, binary) {
    candidate = binary;
    const now = Math.floor(Date.now() / 1000);
    const payload = Buffer.from(JSON.stringify({
      schema: 1, version, min_launcher: '0.1.0', ipc: 1, state_schema: 1,
      issued_at: now - 60, expires_at: now + 3600,
      artifacts: { [platform]: { url: origin + '/runtime', size: binary.length, sha256: crypto.createHash('sha256').update(binary).digest('hex') } },
    }));
    manifest = Buffer.from(JSON.stringify({ payload: payload.toString('base64'), signature: crypto.sign(null, payload, privateKey).toString('base64') }));
  }
  publish('0.1.1', fs.readFileSync(healthy));
  const statuses = [];
  const calls = [];
  const client = fixture.client(async (delivery) => {
    calls.push(delivery.batchId);
    entered.resolve();
    await releaseConsumer.promise;
    assert.equal(delivery.cancelled, false);
    return sdk.DeliveryResult.accepted('durable-consumer-receipt');
  }, { runtimePath: launcher, onStatus: (state, reason) => statuses.push({ state, reason }) });
  await client.waitUntilRegistered(15000);
  await waitFor(() => calls.length === 1, 'consumer never started');
  await waitFor(() => statuses.some((status) => status.state === 'update_available'), 'signed candidate was not discovered');
  const controlsBefore = fixture.controlCount;
  await waitFor(() => fixture.controlCount > controlsBefore, 'update blocked independent controls', 5000);
  const pointer = path.join(fixture.directory, 'updates/active.json');
  assert.equal(JSON.parse(fs.readFileSync(pointer, 'utf8')).trial ?? null, null, 'update interrupted an active callback');
  const identity = fixture.state();
  releaseConsumer.resolve();
  await waitFor(() => statuses.some((status) => status.state === 'update_applied'), 'healthy candidate did not become active');
  await waitFor(() => fixture.registrations.includes('0.1.1'), 'updated core did not register');
  await client.stop();
  assert.deepEqual(calls, ['stable-batch']);
  assert.equal(fixture.feedCalls, 1);
  assert.equal(fixture.state().delivery.phase, 'accepted');
  for (const field of ['agent_id', 'installation_id', 'external_agent_id', 'context']) assert.deepEqual(fixture.state()[field], identity[field]);
  assert.equal(JSON.parse(fs.readFileSync(pointer, 'utf8')).active.version, '0.1.1');
  assert.equal(fs.readFileSync(pointer, 'utf8').includes('private-fixture-credential'), false);
  assert.ok(releaseRequests.length > 1);
  assert.ok(releaseRequests.every((request) => request.authorization === undefined), 'application credential leaked to release channel');

  // A correctly signed/hash-matched but non-executable candidate reaches the
  // real launch boundary and must restore the previously updated runtime.
  gateManifest = false;
  publish('0.1.2', Buffer.from('This signed fixture intentionally cannot execute.'));
  statuses.length = 0;
  const registrationsBefore = fixture.registrations.length;
  const second = fixture.client(async (delivery) => {
    calls.push(delivery.batchId);
    return sdk.DeliveryResult.accepted('unexpected-repeat');
  }, { runtimePath: launcher, onStatus: (state, reason) => statuses.push({ state, reason }) });
  await second.waitUntilRegistered(15000);
  await waitFor(() => statuses.some((status) => status.state === 'update_rolled_back'), 'unlaunchable candidate did not trigger rollback');
  await waitFor(() => fixture.registrations.length >= registrationsBefore + 2, 'previous healthy runtime did not recover after rollback');
  await second.stop();
  const restored = JSON.parse(fs.readFileSync(pointer, 'utf8'));
  assert.equal(restored.active.version, '0.1.1');
  assert.equal(restored.rejected, '0.1.2');
  assert.equal(restored.trial ?? null, null);
  assert.equal(fixture.registrations.at(-1), '0.1.1');
  assert.equal(fixture.state().delivery.phase, 'accepted');
  assert.deepEqual(calls, ['stable-batch']);
  assert.equal(fixture.feedCalls, 1);
  for (const field of ['agent_id', 'installation_id', 'external_agent_id', 'context']) assert.deepEqual(fixture.state()[field], identity[field]);

  const requestsBefore = releaseRequests.length;
  const third = fixture.client(async (delivery) => {
    calls.push(delivery.batchId);
    return sdk.DeliveryResult.accepted('unexpected-repeat');
  }, { runtimePath: launcher, autoUpdate: false });
  await third.waitUntilRegistered(15000);
  await delay(1200);
  await third.stop();
  assert.equal(fixture.registrations.at(-1), '0.1.1', 'restart forgot the last healthy cached core');
  assert.equal(releaseRequests.length, requestsBefore, 'autoUpdate=false still contacted release channel');
  assert.deepEqual(calls, ['stable-batch']);
  assert.equal(fixture.feedCalls, 1);
  assert.ok(releaseRequests.every((request) => request.authorization === undefined));
});
