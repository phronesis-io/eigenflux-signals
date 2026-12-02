'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const os = require('node:os');
const { pathToFileURL } = require('node:url');
const { spawn } = require('node:child_process');
const { once } = require('node:events');
const { RuntimeFixture, waitFor } = require('../../typescript/test/fixture-runtime.cjs');
const { sdk } = require('../../typescript/test/fixture-runtime.cjs');
const entry = process.env.EIGENFLUX_SDK_EXAMPLE_ENTRYPOINT;
assert(entry, 'installed example entrypoint required');

function delivery() {
  return { batchId: 'compat-batch', sequence: 1, agentId: 'agent',
    feed: { items: [{ item_id: 'item' }] }, items: [{ item_id: 'item' }],
    deadlineAt: Date.now() + 30000, cancelled: false, signal: new AbortController().signal };
}

test('historical installed example retains durable acceptance and restart lookup', async () => {
  const exported = await import(pathToFileURL(entry).href);
  const Inbox = Object.values(exported).find(value => typeof value === 'function' && value.prototype?.accept && value.prototype?.status && value.prototype?.close);
  assert(Inbox, 'archive has no durable example adapter');
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'sdk-example-compat-'));
  try {
    let inbox = new Inbox(path.join(dir, 'existing.sqlite'));
    const receipt = inbox.accept(delivery());
    assert.equal(receipt.status, 'accepted');
    inbox.close();
    inbox = new Inbox(path.join(dir, 'existing.sqlite'));
    assert.equal(inbox.status('compat-batch').receipt, receipt.receipt);
    assert.equal(inbox.accept(delivery()).receipt, receipt.receipt);
    assert.equal(inbox.status('missing').status, sdk.DeliveryResult.notAccepted().status);
    inbox.close();
  } finally { fs.rmSync(dir, { recursive: true, force: true }); }
});

test('historical installed main consumes Feed through its actual bundled launcher', { timeout: 45000 }, async (t) => {
  const fixture = await new RuntimeFixture().start();
  let child;
  let closed;
  t.after(async () => {
    try {
      if (child && child.exitCode === null) {
        child.stdin.end('stop\n');
        const timer = setTimeout(() => child.kill('SIGTERM'), 5000);
        try { await closed; } finally { clearTimeout(timer); }
      }
    } finally { await fixture.close(); }
  });
  const context = path.join(fixture.directory, 'context.json');
  fs.writeFileSync(context, JSON.stringify({ summary: 'Private Example Agent fixture focus' }), { mode: 0o600 });
  const source = fs.readFileSync(entry, 'utf8');
  const keys = [...source.matchAll(/process\.env\.([A-Z][A-Z0-9_]*)/g)].map(match => match[1]);
  const product = source.match(/runtimeName:\s*["']([^"']+)["']/);
  assert(product, 'historical product identity is not recognized');
  fixture.expectedRuntimeName = product[1];
  fixture.expectedRuntimeVersion = '1.0.0';
  fixture.expectedExternalAgentID = 'compat-agent';
  const settings = { STATE_DIR: fixture.directory, CONTEXT_FILE: context, AGENT_ID: 'compat-agent', PRODUCT_VERSION: '1.0.0', POLL_SECONDS: '3600' };
  const environment = { ...process.env, EIGENFLUX_BASE_URL: fixture.baseUrl, EIGENFLUX_APP_CREDENTIAL: 'private-fixture-credential' };
  for (const [suffix, value] of Object.entries(settings)) {
    const key = keys.find(name => name.endsWith('_' + suffix));
    assert(key, 'historical example configuration is not recognized');
    environment[key] = value;
  }
  const harness = `import { main } from ${JSON.stringify(pathToFileURL(entry).href)};
    process.stdin.once('data', () => { process.stdin.pause(); process.emit('SIGINT'); }); try { await main(); } catch(error) { console.error(error.message); process.exitCode=1; }`;
  child = spawn(process.execPath, ['--input-type=module', '-e', harness], {
    cwd: fixture.directory, env: environment, windowsHide: true, stdio: ['pipe', 'ignore', 'pipe'],
  });
  child.stderr.on('data', () => {});
  closed = once(child, 'close');
  await waitFor(() => fixture.state()?.delivery?.phase === 'accepted', 'historical main did not persist acceptance', 25000);
  child.stdin.end('stop\n');
  const [code] = await closed;
  assert.equal(code, 0);
  assert.equal(fixture.feedCalls, 1);
  assert.equal(fixture.registrationBodies.length, 1);
});
