// @ts-nocheck
import assert from 'node:assert/strict';
import test from 'node:test';
import { applyManagedSuggestions, changeOnboardingMethod, createDraftSession, deploymentMethods, draftMatchesConfiguration, importedOnboardingDraft, newOnboardingDraft, selectOnboardingDraft } from '#lib/onboarding-draft.js';

const deferred = () => {
  let resolve, reject;
  const promise = new Promise((yes, no) => { resolve = yes; reject = no; });
  return { promise, resolve, reject };
};
const confirmed = { configuration: { state: 'valid', exists: true, revision: 'saved', definition: { kind: 'minecraft-java' } }, readiness: [] };

test('only the exact completed confirmation can enter authority revalidation; it stays frozen until a read resolves conflict', async () => {
  const draft = newOnboardingDraft({ kind: 'generic-server', method: 'exec' });
  const session = createDraftSession(draft, () => {});
  let writes = 0;
  const saved = await session.submit(async () => { writes++; return confirmed; }, async () => null);
  assert.equal(session.state.status, 'initialized');
  assert.equal(session.reset(draft), false);
  assert.equal(session.invalidateConfirmation({ ...confirmed }), false);
  assert.equal(session.invalidateConfirmation(saved), true);
  assert.equal(session.state.status, 'uncertain');
  await session.submit(async () => { writes++; return confirmed; }, async () => null);
  assert.equal(writes, 1, 'Revalidation must not automatically retry the write.');
  await session.checkAuthority(async () => null);
  assert.equal(session.state.status, 'editing');
  assert.equal(session.state.draft, draft);
  assert.ok(session.state.error.includes('authority changed'));
});

test('Managed recommendations fill empty untouched fields without replacing input or cleared shared arguments', () => {
  const initial = newOnboardingDraft({ kind: 'minecraft-java' });
  const description = { groups: [{ fields: [
    { key: 'name', type: 'text', suggestedValue: 'Recommended name' },
    { key: 'config.platform', type: 'select', optionsStatus: 'ready', options: [{ value: 'vanilla' }], suggestedValue: 'vanilla' },
    { key: 'config.version', type: 'select', optionsStatus: 'ready', options: [{ value: '1.21.1' }], suggestedValue: '1.21.1' },
    { key: 'process.java.initialHeap', type: 'text', suggestedValue: '1G' },
    { key: 'process.java.maximumHeap', type: 'text', suggestedValue: '4G' },
    { key: 'process.java.args', type: 'argv', suggestedValue: ['nogui'] },
    { key: 'kind', type: 'text', suggestedValue: 'other-game' },
    { key: 'process.exec.command', type: 'text', suggestedValue: 'do-not-run' }
  ] }] };
  const suggested = applyManagedSuggestions(initial, description, {});
  assert.equal(suggested.name, 'Recommended name');
  assert.deepEqual(suggested.config, { platform: 'vanilla', version: '1.21.1' });
  assert.deepEqual(suggested.process.java.args, ['nogui']);
  assert.equal(suggested.process.java.maximumHeap, '4G');
  assert.equal(suggested.kind, initial.kind);
  assert.equal(suggested.process.exec, undefined);
  assert.equal(initial.name, null);
  assert.equal(applyManagedSuggestions(suggested, description, {}), undefined, 'recommendations must settle, not reapply forever');
  initial.name = 'My name';
  initial.config.version = 'pinned-exact-version';
  const protectedInput = applyManagedSuggestions(initial, description, { name: true, 'process.java.maximumHeap': true, 'process.script.args': true, 'config.platform': true });
  assert.equal(protectedInput.name, 'My name');
  assert.equal(protectedInput.config.version, 'pinned-exact-version');
  assert.equal(protectedInput.config.platform, '');
  assert.equal(protectedInput.process.java.maximumHeap, null);
  assert.deepEqual(protectedInput.process.java.args, []);
  const unavailable = structuredClone(description);
  unavailable.groups[0].fields.find(field => field.key === 'config.version').optionsStatus = 'unavailable';
  assert.equal(applyManagedSuggestions(newOnboardingDraft({ kind: 'minecraft-java' }), unavailable, {}).config.version, undefined);
});

test('imported definitions retain full setup and process parameters instead of new-draft defaults', () => {
  const definition = {
    kind: 'minecraft-java', name: null, config: { platform: 'forge', version: '1.20.1', platformVersion: '47.4.0' },
    setup: { mode: 'hook', hook: { unix: 'setup.sh', windows: 'setup.cmd', args: ['--label', 'My pack'], timeoutSeconds: 120 } },
    process: { family: 'java', java: { mode: 'argfile', minimumVersion: 17, initialHeap: null, maximumHeap: '6G', jvmArgs: [], args: [], jar: null, unixArgsFile: 'libs/unix_args.txt', windowsArgsFile: 'libs/win_args.txt' }, stop: { method: 'stdin', command: 'quit', timeoutSeconds: 45 } }
  };
  const draft = importedOnboardingDraft(definition);
  const { runtimeId, ...retained } = draft;
  assert.equal(runtimeId, 'auto');
  assert.deepEqual(retained, definition);
  const changedPlatform = selectOnboardingDraft(draft, { kind: draft.kind, method: 'existing-jar', platform: 'neoforge' });
  assert.deepEqual(changedPlatform.process, definition.process);
  assert.deepEqual(changedPlatform.setup, definition.setup);
  draft.process.java.maximumHeap = '8G';
  assert.equal(definition.process.java.maximumHeap, '6G', 'Editing the reviewed draft must not mutate the source snapshot.');
});

test('new JAR drafts default to server.jar but preserve custom or deliberately cleared targets', () => {
  const selection = { kind: 'minecraft-java', platform: 'vanilla', method: 'existing-jar' };
  const initial = newOnboardingDraft(selection);
  assert.equal(initial.process.java.jar, 'server.jar');
  for (const path of ['packs/custom-server.jar', '']) {
    const edited = structuredClone(initial);
    edited.process.java.jar = path;
    const platformChange = selectOnboardingDraft(edited, { ...selection, platform: 'fabric' });
    assert.equal(platformChange.process.java.jar, path);
    const script = selectOnboardingDraft(edited, { ...selection, method: 'script' });
    const restored = selectOnboardingDraft(script, selection, edited);
    assert.equal(restored.process.java.jar, path, 'Returning to JAR must not reapply the initial default.');
  }
});

test('deployment choices change fields and preserve input, never the selected game', () => {
  for (const kind of ['generic-server', 'minecraft-java']) {
    const initial = newOnboardingDraft({ kind, method: 'script', platform: 'vanilla' });
    initial.name = 'Chosen game';
    initial.process.script.args = ['--name', 'Kept argument'];
    for (const method of deploymentMethods(kind)) {
      const selected = selectOnboardingDraft(initial, { kind: initial.kind, method });
      assert.equal(selected.kind, initial.kind);
      assert.equal(selected.name, initial.name);
      if (method === 'script' || method === 'exec') {
        assert.equal(selected.process.family, method);
        assert.equal(selected.runtimeId, undefined);
        assert.equal(selected.process.java, undefined);
        assert.deepEqual(selected.process[method].args, initial.process.script.args);
      } else {
        assert.equal(kind, 'minecraft-java');
        assert.equal(selected.process.family, 'java');
        assert.equal(selected.setup.mode, method === 'managed' ? 'managed' : 'external');
        assert.deepEqual(selected.process.java.args, initial.process.script.args);
      }
    }
  }
});

test('explicitly loading another authoritative snapshot clears obsolete derived state', async () => {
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

test('platform and workload choices preserve common input without carrying inactive provider config', async () => {
  const current = newOnboardingDraft({ kind: 'minecraft-java', platform: 'vanilla' });
  current.name = 'Never discard';
  current.config.version = '1.21.1';
  current.process.java.initialHeap = '2G';
  current.process.java.maximumHeap = '6G';
  current.process.java.jvmArgs = ['-Dtyped=true'];
  current.process.java.args = ['nogui', '--name', 'A world'];
  const fabric = selectOnboardingDraft(current, { kind: current.kind, method: 'managed', platform: 'fabric' });
  assert.equal(fabric.name, current.name);
  assert.equal(fabric.config.version, '1.21.1');
  assert.deepEqual(fabric.process.java, current.process.java);
  const exec = selectOnboardingDraft(fabric, { kind: 'generic-server', method: 'exec' });
  assert.equal(exec.name, current.name);
  assert.deepEqual(exec.config, {});
  assert.deepEqual(exec.process.exec.args, current.process.java.args);
  const restored = selectOnboardingDraft(exec, { kind: current.kind, method: 'managed' }, fabric);
  assert.equal(restored.process.java.initialHeap, '2G');
  assert.deepEqual(restored.process.java.jvmArgs, ['-Dtyped=true']);
  const session = createDraftSession(current, () => {});
  const old = deferred();
  const pending = session.query('describe', () => old.promise);
  session.choose(fabric);
  old.resolve({ canSubmit: true, groups: ['old vanilla'] });
  await pending;
  assert.equal(session.state.draft.name, current.name);
  assert.equal(session.state.draft.config.platform, 'fabric');
  assert.equal(session.state.descriptionCurrent, false);
  assert.equal(session.state.results.describe, undefined);
  const jar = newOnboardingDraft({ kind: 'minecraft-java', platform: 'vanilla', method: 'existing-jar' });
  jar.process.java.jar = 'already-selected.jar';
  const changedPlatform = selectOnboardingDraft(jar, { kind: jar.kind, platform: 'fabric', method: 'existing-jar' });
  assert.equal(changedPlatform.process.java.jar, 'already-selected.jar');
  assert.deepEqual(changedPlatform.setup, jar.setup);
});

test('lost draft-update recovery requires saved parameters to match, not just existence', () => {
  const draft = newOnboardingDraft({ kind: 'generic-server', method: 'exec' });
  draft.name = 'Requested edit';
  draft.process.exec.command = 'cat';
  const saved = { exists: true, definition: { ...draft, name: 'Old saved name' }, local: { java: null } };
  assert.equal(draftMatchesConfiguration(draft, saved), false);
  saved.definition.name = draft.name;
  assert.equal(draftMatchesConfiguration(draft, saved), true);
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

test('ordinary edits retain displayed options and all text while invalidating submission eligibility', async () => {
  const initial = newOnboardingDraft({ kind: 'minecraft-java' });
  initial.name = 'Keep my server';
  initial.process.java.initialHeap = '2G';
  initial.process.java.jvmArgs = ['-Dlabel=My server'];
  const session = createDraftSession(initial, () => {});
  const displayed = { groups: [{ fields: [{ key: 'config.platform', options: ['vanilla', 'fabric'] }] }], canSubmit: true };
  await session.query('describe', async () => displayed);
  assert.equal(session.state.descriptionCurrent, true);
  // The first platform selection completes input; it isn't a platform switch.
  session.edit({ ...session.state.draft, config: { platform: 'fabric' } }, 'config.platform');
  assert.equal(session.state.generation, 0);
  assert.equal(session.state.draft.name, 'Keep my server');
  assert.equal(session.state.draft.process.java.initialHeap, '2G');
  assert.deepEqual(session.state.draft.process.java.jvmArgs, ['-Dlabel=My server']);
  assert.equal(session.state.results.describe, displayed);
  assert.equal(session.state.descriptionCurrent, false);
  const pending = deferred();
  const validation = session.query('describe', () => pending.promise);
  assert.equal(session.state.results.describe, displayed);
  assert.equal(session.state.descriptionCurrent, false);
  pending.reject(new Error('catalog offline'));
  await validation;
  assert.equal(session.state.results.describe, displayed);
  assert.equal(session.state.descriptionCurrent, false);
  await session.query('describe', async () => ({ ...displayed, canSubmit: false }));
  assert.equal(session.state.descriptionCurrent, true);
  assert.equal(session.state.results.describe.canSubmit, false);
});

test('typing does not cancel the independent runtime scan or remove its selection', async () => {
  const draft = newOnboardingDraft({ kind: 'minecraft-java', platform: 'vanilla' });
  draft.runtimeId = 'system:selected';
  const session = createDraftSession(draft, () => {});
  const inventory = deferred();
  const scan = session.query('inventory', () => inventory.promise);
  session.edit({ ...session.state.draft, name: 'Typed while scanning' }, 'name');
  assert.equal(session.state.pending.inventory, true);
  const result = { runtimes: [{ id: 'system:selected', valid: true }] };
  inventory.resolve(result);
  await scan;
  assert.equal(session.state.results.inventory, result);
  assert.equal(session.state.draft.runtimeId, 'system:selected');
});

test('changing launch method in the same workload keeps name, memory, argv and runtime', () => {
  const current = newOnboardingDraft({ kind: 'minecraft-java', platform: 'vanilla' });
  current.name = 'Existing input';
  current.runtimeId = 'system:selected';
  current.config.version = '1.21.1';
  current.process.java.initialHeap = '2G';
  current.process.java.maximumHeap = '6G';
  current.process.java.jvmArgs = ['-Dlabel=My server'];
  current.process.java.args = ['nogui'];
  const external = changeOnboardingMethod(current, 'existing-jar');
  assert.equal(external.name, current.name);
  assert.equal(external.runtimeId, current.runtimeId);
  assert.deepEqual(external.config, current.config);
  assert.deepEqual(external.process.java, { ...current.process.java, mode: 'jar', jar: 'server.jar', unixArgsFile: null, windowsArgsFile: null });
  external.process.java.jar = 'selected.jar';
  const managed = changeOnboardingMethod(external, 'managed');
  assert.equal(managed.process.java.jar, undefined);
  assert.equal(managed.process.java.mode, undefined);
  assert.equal(managed.process.java.initialHeap, '2G');
  assert.equal(managed.name, 'Existing input');
  assert.deepEqual(managed.process.java.args, ['nogui']);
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
