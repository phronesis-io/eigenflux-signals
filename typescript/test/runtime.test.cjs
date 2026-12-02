'use strict';

const test = require('node:test');
const assert = require('node:assert/strict');
const { RuntimeFixture, delay, deferred, sdk, waitFor } = require('./fixture-runtime.cjs');

async function fixture(t) {
  const value = await new RuntimeFixture().start();
  t.after(() => value.close());
  return value;
}

test('compiled Go scheduling persists accepted Feed and preserves identity across restart', { timeout: 120000 }, async (t) => {
  const f = await fixture(t);
  const calls = [];
  const push = async (delivery) => {
    assert.equal(delivery.cancelled, false);
    assert.equal(delivery.signal.aborted, false);
    assert.equal(delivery.agentId, '9007199254740995');
    assert.equal(delivery.items[0].item_id, '9007199254740993');
    calls.push(delivery.batchId);
    return sdk.DeliveryResult.accepted('durable-receipt');
  };
  const client = f.client(push);
  await client.waitUntilReady(15000);
  await client.waitUntilRegistered(15000);
  await waitFor(() => f.state()?.delivery?.phase === 'accepted', 'accepted delivery was not persisted');
  const before = f.state();
  await client.stop();
  assert.equal(f.contextWrites, 1);
  assert.equal(f.feedCalls, 1);
  assert.equal(JSON.stringify(before).includes('private-fixture-credential'), false);
  const restarted = f.client(push);
  await restarted.waitUntilRegistered(15000);
  await waitFor(() => f.controlCount > 1, 'independent control did not resume');
  await delay(1200);
  await restarted.stop();
  const after = f.state();
  for (const field of ['agent_id', 'installation_id', 'external_agent_id', 'context']) assert.deepEqual(after[field], before[field]);
  assert.notEqual(f.registrationBodies[0].runtime_instance_id, f.registrationBodies[1].runtime_instance_id);
  assert.deepEqual(calls, ['stable-batch']);
  assert.equal(f.feedCalls, 1, 'hourly schedule regenerated the accepted batch after restart');
});

test('remote disable cancels a live callback and unknown acceptance is never blindly resent', { timeout: 60000 }, async (t) => {
  const f = await fixture(t);
  const entered = deferred();
  const cancelled = deferred();
  const calls = [];
  const push = async (delivery) => {
    calls.push(delivery.batchId);
    entered.resolve();
    await new Promise((resolve) => {
      if (delivery.signal.aborted) resolve();
      else delivery.signal.addEventListener('abort', resolve, { once: true });
    });
    assert.equal(delivery.cancelled, true);
    cancelled.resolve();
    return sdk.DeliveryResult.unknown();
  };
  const client = f.client(push);
  await waitFor(() => calls.length === 1, 'consumer callback was not invoked');
  f.disabled = true;
  await Promise.race([cancelled.promise, delay(10000).then(() => { throw new Error('control did not cancel callback'); })]);
  await waitFor(() => f.state()?.delivery?.phase === 'unknown', 'cancellation did not persist unknown delivery');
  await client.stop();
  f.disabled = false;
  const restarted = f.client(push);
  await restarted.waitUntilRegistered(15000);
  const controlsBefore = f.controlCount;
  await waitFor(() => f.controlCount > controlsBefore, 'controls did not resume over the unknown batch');
  await delay(1200);
  await restarted.stop();
  assert.deepEqual(calls, ['stable-batch']);
  assert.equal(f.feedCalls, 1);
});

test('an authoritative resolver recovers unknown delivery on restart without repeating the effect', { timeout: 60000 }, async (t) => {
  const f = await fixture(t);
  let pushCalls = 0;
  const first = f.client(async () => { pushCalls++; return sdk.DeliveryResult.unknown(); });
  await waitFor(() => f.state()?.delivery?.phase === 'unknown', 'unknown delivery was not persisted');
  await waitFor(() => f.reportedUnknown, 'unknown consumer state was not reported', 5000);
  await first.stop();
  let resolved = 0;
  const restarted = f.client(async () => { pushCalls++; return sdk.DeliveryResult.accepted('unexpected'); }, {
    deliveryStatus: async (delivery) => {
      assert.equal(delivery.batchId, 'stable-batch');
      resolved++;
      return sdk.DeliveryResult.accepted('durable-original-receipt');
    },
  });
  // The Go core persists a 30-second resolver backoff; restarting the wrapper
  // must respect that deadline rather than manufacture an immediate retry.
  await waitFor(() => f.state()?.delivery?.phase === 'accepted', 'resolver acceptance was not persisted', 45000);
  await restarted.stop();
  assert.equal(pushCalls, 1);
  assert.equal(resolved, 1);
  assert.equal(f.feedCalls, 1);
});

test('a lost Feed POST response recovers the persisted batch with no second generation', { timeout: 60000 }, async (t) => {
  const f = await fixture(t);
  f.losePostResponse = true;
  const calls = [];
  const client = f.client(async (delivery) => { calls.push(delivery.batchId); return sdk.DeliveryResult.accepted('recovered'); });
  await waitFor(() => f.state()?.delivery?.phase === 'accepted', 'lost response was not recovered', 20000);
  await client.stop();
  assert.equal(f.feedCalls, 1);
  assert.deepEqual(calls, ['stable-batch']);
});

test('empty Feed does not invoke the consumer or generate extra rounds', { timeout: 60000 }, async (t) => {
  const f = await fixture(t);
  f.emptyFeed = true;
  let calls = 0;
  const client = f.client(async () => { calls++; return sdk.DeliveryResult.accepted('unexpected'); });
  await waitFor(() => f.state()?.last_sequence === 1, 'empty batch did not become durable');
  await delay(1200);
  await client.stop();
  assert.equal(calls, 0);
  assert.equal(f.feedCalls, 1);
});


test('configured ten-minute cadence is passed to the Go core without wrapper-owned scheduling', { timeout: 60000 }, async (t) => {
  const f = await fixture(t);
  f.requestedInterval = 600;
  const client = f.client(async () => sdk.DeliveryResult.accepted('configured-cadence'), { feedPollIntervalSeconds: 600 });
  await waitFor(() => f.state()?.delivery?.phase === 'accepted', 'configured-cadence delivery did not complete');
  await client.stop();
  assert.equal(f.registrationBodies[0].feed_poll_interval_seconds, 600);
  assert.ok(f.state().next_poll_at > Date.now() + 550000, 'server cadence was not persisted');
  assert.equal(f.feedCalls, 1);
});
