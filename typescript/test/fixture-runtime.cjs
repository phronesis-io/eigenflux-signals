'use strict';

const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const ROOT = path.resolve(__dirname, '../..');
const SUFFIX = process.platform === 'win32' ? '.exe' : '';
const installedPackage = process.env.EIGENFLUX_SDK_NODE_PACKAGE;
const sdkPath = installedPackage ? path.resolve(installedPackage) : path.resolve(__dirname, '../dist/index.js');
const sdk = require(sdkPath);

function delay(milliseconds) {
  return new Promise((resolve) => setTimeout(resolve, milliseconds));
}

async function waitFor(predicate, message, timeout = 15000) {
  const deadline = Date.now() + timeout;
  while (Date.now() < deadline) {
    const value = predicate();
    if (value) return value;
    await delay(20);
  }
  throw new Error(message);
}

function deferred() {
  let resolve;
  const promise = new Promise((done) => { resolve = done; });
  return { promise, resolve };
}

function goBuild(binary, source, flags = '') {
  const result = spawnSync('go', ['build', '-trimpath', '-buildvcs=false', '-ldflags', '-s -w ' + flags, '-o', binary, source], {
    cwd: ROOT,
    encoding: 'utf8',
    timeout: 180000,
    windowsHide: true,
  });
  assert.equal(result.status, 0, 'fixture Go build failed: ' + result.stderr);
}

let developmentBinary;
function runtimeBinary() {
  if (installedPackage) {
    // Installed acceptance must run the actual bundled launcher, never a source fallback.
    const binary = path.join(path.dirname(require.resolve(sdkPath)), '../bin/eigenflux-sdk-launcher' + SUFFIX);
    assert.ok(fs.statSync(binary).isFile(), 'installed package is missing its native launcher');
    return binary;
  }
  if (process.env.EIGENFLUX_SDK_RUNTIME) return path.resolve(process.env.EIGENFLUX_SDK_RUNTIME);
  if (!developmentBinary) {
    const work = path.join(ROOT, 'build', 'node-fixture');
    fs.mkdirSync(work, { recursive: true });
    const flags = '-X github.com/phronesis-io/eigenflux-sdk/internal/core.Version=0.1.3';
    goBuild(path.join(work, 'eigenflux-sdk-runtime' + SUFFIX), './cmd/eigenflux-sdk-runtime', flags);
    developmentBinary = path.join(work, 'eigenflux-sdk-launcher' + SUFFIX);
    goBuild(developmentBinary, './cmd/eigenflux-sdk-launcher', flags);
  }
  return developmentBinary;
}

class RuntimeFixture {
  constructor() {
    this.directory = fs.mkdtempSync(path.join(os.tmpdir(), 'eigenflux-node-state-'));
    this.disabled = false;
    this.feedCalls = 0;
    this.controlCount = 0;
    this.registrations = [];
    this.registrationBodies = [];
    this.contextWrites = 0;
    this.contextRevision = 0;
    this.requestedInterval = 3600;
    this.expectedRuntimeName = 'reference-agent';
    this.expectedRuntimeVersion = '2.0.0';
    this.expectedExternalAgentID = 'reference-agent-fixture-agent';
    this.feed = { batch: { status: 'none', sequence: 0 } };
    this.authorization = [];
    this.errors = [];
    this.reportedUnknown = false;
    this.losePostResponse = false;
    this.emptyFeed = false;
    this.clients = [];
    this.binary = runtimeBinary();
    this.defaultBinary = this.binary;
  }

  async start() {
    this.server = http.createServer((request, response) => {
      void this.handle(request, response).catch((error) => {
        this.errors.push(error);
        if (!response.headersSent) response.writeHead(500, { 'content-type': 'application/json' });
        response.end(JSON.stringify({ code: 500, error: { code: 'FIXTURE_FAILURE' } }));
      });
    });
    await new Promise((resolve) => this.server.listen(0, '127.0.0.1', resolve));
    this.baseUrl = 'http://127.0.0.1:' + this.server.address().port;
    return this;
  }

  policy() {
    return {
      business_enabled: !this.disabled,
      reason: this.disabled ? 'APP_DISABLED' : '',
      policy_revision: 'global:app:agent',
      valid_for_seconds: 90,
      next_control_check_seconds: 1,
      effective_feed_poll_interval_seconds: this.requestedInterval,
    };
  }

  reply(response, status, data) {
    const raw = JSON.stringify(data);
    response.writeHead(status, { 'content-type': 'application/json', 'content-length': Buffer.byteLength(raw) });
    response.end(raw);
  }

  async handle(request, response) {
    this.authorization.push(request.headers.authorization);
    assert.equal(request.headers.authorization, 'Bearer private-fixture-credential');
    const chunks = [];
    for await (const chunk of request) chunks.push(chunk);
    const raw = Buffer.concat(chunks).toString();
    const body = raw ? JSON.parse(raw) : {};
    let data;
    if (request.url.endsWith('/installations')) {
      assert.equal(body.integration_source, 'sdk');
      assert.equal(body.feed_poll_interval_seconds, this.requestedInterval);
      assert.equal(body.runtime_name, this.expectedRuntimeName);
      assert.equal(body.runtime_version, this.expectedRuntimeVersion);
      assert.equal(body.external_agent_id, this.expectedExternalAgentID);
      assert.ok(body.sdk_version);
      assert.ok(body.runtime_instance_id);
      if (this.registrationBodies.length) assert.equal(body.installation_id, 'fixture-installation');
      this.registrationBodies.push(body);
      this.registrations.push(body.sdk_version);
      data = { agent: { agent_id: '9007199254740995', app_id: 'reference-agent-fixture' }, installation: { installation_id: 'fixture-installation' }, policy: this.policy() };
    } else if (request.url.endsWith('/control:check')) {
      assert.equal(request.headers['x-eigenflux-installation-id'], 'fixture-installation');
      this.controlCount++;
      if (body.sdk_state === 'delivery_unknown') {
        assert.ok(['consumer_outcome_unknown', 'awaiting_consumer_resolution'].includes(body.sdk_failure_code));
        assert.deepEqual(Object.keys(body).sort(), ['installation_id', 'runtime_instance_id', 'sdk_failure_code', 'sdk_state']);
        this.reportedUnknown = true;
      }
      data = this.policy();
    } else if (request.url.endsWith('/context')) {
      if (request.method === 'PUT') {
        this.contextRevision = body.source_revision;
        this.contextWrites++;
        assert.equal(body.summary, 'Private Example Agent fixture focus');
      }
      if (!this.contextRevision) {
        this.reply(response, 404, { code: 404, error: { code: 'CONTEXT_NOT_FOUND' } });
        return;
      }
      data = { source_revision: this.contextRevision, status: 'ready', applied_matching_version: this.contextRevision };
    } else if (request.url.endsWith('/feed')) {
      if (request.method === 'POST') {
        this.feedCalls++;
        assert.equal(body.sequence, 1);
        assert.equal(body.limit, 20);
        this.feed = {
          batch: { status: 'ready', sequence: 1, batch_id: 'stable-batch', matching_version: 1, item_count: this.emptyFeed ? 0 : 1, next_poll_at: Date.now() + this.requestedInterval * 1000 },
          feed: { schema_version: 'integration.feed.v1', matching_version: 1, items: this.emptyFeed ? [] : [{ item_id: '9007199254740993', summary: 'Personalized fixture data' }] },
        };
      }
      data = this.feed;
      if (request.method === 'POST' && this.losePostResponse) {
        this.losePostResponse = false;
        request.socket.destroy();
        return;
      }
    } else {
      this.reply(response, 404, { code: 404, error: { code: 'NOT_FOUND' } });
      return;
    }
    this.reply(response, 200, { code: 0, data });
  }

  client(pushToAgent, options = {}) {
    const client = new sdk.Client({
      baseUrl: this.baseUrl,
      appCredential: 'private-fixture-credential',
      externalAgentId: 'reference-agent-fixture-agent',
      runtimeName: 'reference-agent',
      runtimeVersion: '2.0.0',
      stateDir: this.directory,
      ...(!installedPackage || this.binary !== this.defaultBinary ? { runtimePath: this.binary } : {}),
      contextProvider: async () => ({ summary: 'Private Example Agent fixture focus' }),
      pushToAgent,
      ...options,
    });
    this.clients.push(client);
    client.start();
    return client;
  }

  state() {
    try { return JSON.parse(fs.readFileSync(path.join(this.directory, 'state.json'), 'utf8')); }
    catch (error) { if (error.code === 'ENOENT') return undefined; throw error; }
  }

  async close() {
    for (const client of this.clients) await client.stop(15000);
    if (this.server) {
      this.server.closeAllConnections();
      await new Promise((resolve) => this.server.close(resolve));
    }
    fs.rmSync(this.directory, { recursive: true, force: true });
    assert.deepEqual(this.errors, [], 'isolated HTTP fixture failed');
  }
}

module.exports = { ROOT, SUFFIX, RuntimeFixture, delay, deferred, goBuild, runtimeBinary, sdk, sdkPath, waitFor };
