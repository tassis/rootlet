// @ts-nocheck
import assert from 'node:assert/strict';
import test from 'node:test';
import { createDraftSession, newOnboardingDraft } from '#lib/onboarding-draft.js';

const deferred = () => {
  let resolve, reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
};
const confirmed = { configuration: { state: 'valid', exists: true, revision: 'saved', definition: { kind: 'minecraft-java' } }, readiness: [] };

test('changing platform discards the entire instance draft and derived state', async () => {
  const session = createDraftSession(newOnboardingDraft({ kind: 'minecraft-java', platform: 'vanilla' }), () => {});
  session.edit({ ...session.state.draft, name: 'Do not carry', process: { family: 'java', java: { initialHeap: '7G', maximumHeap: '8G', args: ['private'], jvmArgs: ['-Dold=true'] } }, runtimeId: 'system:old' }, 'name');
  await session.query('describe', async () => ({ catalog: { revision: 'old' }, diagnostics: ['old'], options: ['old'] }));
  await session.query('preview', async () => 'old preview');
  await session.query('validation', async () => { throw new Error('old error'); });
  assert.equal(session.reset(newOnboardingDraft({ kind: 'minecraft-java', platform: 'fabric' })), true);
  assert.deepEqual(session.state.draft, newOnboardingDraft({ kind: 'minecraft-java', platform: 'fabric' }));
  assert.deepEqual(session.state.results, {});
  assert.deepEqual(session.state.errors, {});
  assert.deepEqual(session.state.touched, {});
  assert.equal(session.state.preview, null);
  assert.equal(session.state.generation, 1);
});

for (const channel of ['describe', 'inventory', 'preview', 'root-detection', 'validation']) {
  test(`late ${channel} success and error cannot contaminate a new kind`, async () => {
    const session = createDraftSession(newOnboardingDraft({ kind: 'minecraft-java' }), () => {});
    const old = deferred();
    const running = session.query(channel, () => old.promise);
    session.reset(newOnboardingDraft({ kind: 'generic-server', method: 'exec' }));
    const current = structuredClone(session.state);
    old.resolve({ old: true });
    await running;
    assert.deepEqual(session.state, current);
    const failed = deferred();
    const staleError = session.query(channel, () => failed.promise);
    session.reset(newOnboardingDraft({ kind: 'minecraft-java', platform: 'neoforge' }));
    const next = structuredClone(session.state);
    failed.reject(new Error('previous draft failed'));
    await staleError;
    assert.deepEqual(session.state, next);
  });
}

test('a later parameter edit invalidates an earlier validation even within one platform', async () => {
  const session = createDraftSession(newOnboardingDraft({ kind: 'minecraft-java', platform: 'fabric' }), () => {});
  const old = deferred();
  const pending = session.query('describe', () => old.promise);
  session.edit({ ...session.state.draft, config: { platform: 'fabric', version: 'new-exact-version' } }, 'config.version');
  await session.query('describe', async () => ({ canSubmit: false, missingParameters: ['config.platformVersion'] }));
  old.resolve({ canSubmit: true });
  await pending;
  assert.equal(session.state.results.describe.canSubmit, false);
});

test('submission freezes identity and accepts its success instead of treating it as a stale query', async () => {
  const session = createDraftSession(newOnboardingDraft({ kind: 'minecraft-java', platform: 'vanilla' }), () => {});
  const commit = deferred();
  const pending = session.submit(() => commit.promise, async () => null);
  assert.equal(session.reset(newOnboardingDraft({ kind: 'generic-server' })), false);
  session.edit({ kind: 'generic-server' }, 'kind');
  assert.equal(session.state.draft.kind, 'minecraft-java');
  commit.resolve(confirmed);
  assert.equal(await pending, confirmed);
  assert.equal(session.state.status, 'initialized');
});

test('lost response reads local authority without repeating bootstrap', async () => {
  let commits = 0;
  const session = createDraftSession(newOnboardingDraft({ kind: 'generic-server', method: 'exec' }), () => {});
  const result = await session.submit(async () => { commits++; throw new Error('connection lost'); }, async () => confirmed);
  assert.equal(result, confirmed);
  assert.equal(commits, 1);
  assert.equal(session.state.status, 'initialized');
});

test('unknown submission outcome stays frozen until authority can actually be read', async () => {
  const session = createDraftSession(newOnboardingDraft({ kind: 'minecraft-java' }), () => {});
  await session.submit(async () => { throw new Error('lost'); }, async () => { throw new Error('offline'); });
  assert.equal(session.state.status, 'uncertain');
  assert.equal(session.reset(newOnboardingDraft({ kind: 'generic-server' })), false);
  let retried = false;
  await session.submit(async () => { retried = true; return confirmed; }, async () => null);
  assert.equal(retried, false);
  await session.checkAuthority(async () => null);
  assert.equal(session.state.status, 'editing');
});

test('authority recovery is single-flight and confirmed initialization cannot be demoted', async () => {
  const session = createDraftSession(newOnboardingDraft({ kind: 'minecraft-java' }), () => {});
  const authority = deferred();
  const submission = session.submit(async () => { throw new Error('lost'); }, () => authority.promise);
  // Allow the rejected commit to begin its authoritative recovery read.
  await Promise.resolve();
  let extraReads = 0;
  assert.equal(await session.checkAuthority(async () => { extraReads++; return null; }), undefined);
  authority.resolve(confirmed);
  assert.equal(await submission, confirmed);
  assert.equal(await session.checkAuthority(async () => { extraReads++; return null; }), undefined);
  assert.equal(extraReads, 0);
  assert.equal(session.state.status, 'initialized');
  assert.equal(session.reset(newOnboardingDraft({ kind: 'generic-server' })), false);
});
