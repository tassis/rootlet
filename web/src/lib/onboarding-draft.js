/** @typedef {import('#lib/onboarding.ts').OnboardingDraft} OnboardingDraft */
/** @typedef {import('#lib/api/rootlet.ts').BootstrapConfirmation} Confirmation */
/** @typedef {'managed' | 'existing-jar' | 'script' | 'exec'} LaunchMethod */

/** Deployment is selected under a game; it never selects a different game.
 * @param {string} kind @returns {LaunchMethod[]}
 */
export function deploymentMethods(kind) {
  return kind === 'minecraft-java' ? ['managed', 'existing-jar', 'script'] : ['script', 'exec'];
}

/** Initial presentation only; game versions, compatibility and defaults come from describe.
 * @param {{kind: string, platform?: string, method?: LaunchMethod}} selection
 * @returns {OnboardingDraft}
 */
export function newOnboardingDraft({ kind, platform = '', method = 'managed' }) {
  const setup = method === 'managed'
    ? { mode: /** @type {const} */ ('managed'), managed: { installer: null } }
    : { mode: /** @type {const} */ ('external'), external: {} };
  const common = { kind, name: null, config: kind === 'minecraft-java' ? { platform } : {}, setup };
  if (method === 'script') return { ...common, process: { family: 'script', script: { unix: null, windows: null, args: [] }, stop: { method: 'terminate', command: null, timeoutSeconds: 30 } } };
  if (method === 'exec') return { ...common, process: { family: 'exec', exec: { command: '', args: [] }, stop: { method: 'terminate', command: null, timeoutSeconds: 30 } } };
  const java = { minimumVersion: null, initialHeap: null, maximumHeap: null, jvmArgs: [], args: [] };
  const process = method === 'managed'
    ? { family: /** @type {const} */ ('java'), java }
    : { family: /** @type {const} */ ('java'), java: { ...java, mode: /** @type {const} */ ('jar'), jar: 'server.jar', unixArgsFile: null, windowsArgsFile: null } };
  return { ...common, process: kind === 'minecraft-java' ? process : { ...process, stop: { method: 'terminate', command: null, timeoutSeconds: 30 } }, runtimeId: 'auto' };
}

/** A parsed declaration is an editable snapshot, not a fresh suggested draft.
 * Preserve the complete process/setup/config (including explicit empty values).
 * @param {import('#lib/rootlet.ts').InstanceDefinition} definition
 * @returns {OnboardingDraft}
 */
export function importedOnboardingDraft(definition) {
  return { ...structuredClone(definition), ...(definition.process.family === 'java' ? { runtimeId: 'auto' } : {}) };
}

/** Change a process contract within one workload, not the workload identity.
 * Common user input survives; incompatible launch targets do not carry over.
 * @param {OnboardingDraft} current @param {LaunchMethod} method
 * @returns {OnboardingDraft}
 */
export function changeOnboardingMethod(current, method) {
  const next = newOnboardingDraft({ kind: current.kind, method });
  next.name = current.name;
  next.config = structuredClone(current.config);
  const before = current.process;
  const after = next.process;
  if (!before || !after) return next;
  const args = before.family === 'java' ? before.java.args : before.family === 'script' ? before.script.args : before.exec.args;
  if (after.family === 'java') {
    after.java.args = [...args];
    if (before.family === 'java') {
      const { minimumVersion, initialHeap, maximumHeap, jvmArgs } = before.java;
      Object.assign(after.java, { minimumVersion, initialHeap, maximumHeap, jvmArgs: [...jvmArgs] });
      next.runtimeId = current.runtimeId;
    }
  } else if (after.family === 'script') after.script.args = [...args];
  else after.exec.args = [...args];
  if (before.stop) after.stop = structuredClone(before.stop);
  return next;
}

/** Choices edit an unused instance; they do not discard its common input.
 * @param {OnboardingDraft} current
 * @param {{kind: string, method: LaunchMethod, platform?: string}} selection
 * @param {OnboardingDraft | undefined} remembered
 * @returns {OnboardingDraft}
 */
export function selectOnboardingDraft(current, selection, remembered) {
  const next = remembered ? structuredClone(remembered) : newOnboardingDraft(selection);
  next.name = current.name;
  const currentMethod = current.setup?.mode === 'managed' ? 'managed' : current.process?.family === 'script' ? 'script' : current.process?.family === 'exec' ? 'exec' : 'existing-jar';
  if (currentMethod === selection.method && (current.kind === selection.kind || (current.setup?.mode === 'external' && next.setup?.mode === 'external'))) {
    // A platform choice is metadata, not a request to blank the already typed
    // JAR/script/executable target or replace an adopted Hook process contract.
    if (current.kind === selection.kind) next.setup = structuredClone(current.setup);
    next.process = structuredClone(current.process);
    next.runtimeId = current.runtimeId;
  }
  if (current.kind === selection.kind) {
    next.config = structuredClone(current.config);
    if (selection.platform !== undefined) {
      next.config = remembered?.config ? structuredClone(remembered.config) : { ...current.config, platform: selection.platform };
      // A loader choice belongs to its platform; retain it in that platform's
      // remembered form, not as an inactive field of a different platform.
      if (!remembered && current.config?.platform !== selection.platform) delete next.config.platformVersion;
    }
  }
  const before = current.process, after = next.process;
  if (!before || !after) return next;
  const args = before.family === 'java' ? before.java.args : before.family === 'script' ? before.script.args : before.exec.args;
  if (after.family === 'java') {
    after.java.args = [...args];
    if (before.family === 'java') {
      const { initialHeap, maximumHeap, jvmArgs, minimumVersion } = before.java;
      Object.assign(after.java, { initialHeap, maximumHeap, minimumVersion, jvmArgs: [...jvmArgs] });
      next.runtimeId = current.runtimeId;
    }
  } else if (after.family === 'script') after.script.args = [...args];
  else after.exec.args = [...args];
  // Do not replace a Java deployment's provider/default stop policy with the
  // default termination policy of a previously displayed script/exec form.
  if (current.kind === selection.kind && before.stop && (after.family !== 'java' || before.family === 'java')) after.stop = structuredClone(before.stop);
  return next;
}

/** Explicit draft parameters must match saved authority before a lost UPDATE
 * response can be called successful. Provider-added omitted defaults are fine.
 * @param {OnboardingDraft} draft
 * @param {import('#lib/api/rootlet.ts').InstanceConfigurationDocument} saved
 */
export function draftMatchesConfiguration(draft, saved) {
  /** @param {unknown} expected @param {unknown} actual @returns {boolean} */
  function matches(expected, actual) {
    if (expected === undefined) return true;
    if (Array.isArray(expected)) return JSON.stringify(expected) === JSON.stringify(actual);
    if (expected && typeof expected === 'object') {
      return !!actual && typeof actual === 'object' && Object.entries(expected).every(([key, value]) => matches(value, /** @type {Record<string, unknown>} */ (actual)[key]));
    }
    return expected === actual;
  }
  const { runtimeId, ...definition } = draft;
  return matches(definition, saved.definition) && (!runtimeId || runtimeId === saved.local?.java?.runtime);
}

/** Apply only explicit provider suggestions to untouched empty Managed inputs.
 * This contains no catalog, version preference or game compatibility rules.
 * @param {OnboardingDraft} draft
 * @param {import('#lib/onboarding.ts').OnboardingDescription} description
 * @param {Record<string, boolean>} touched
 */
export function applyManagedSuggestions(draft, description, touched) {
  if (draft.setup?.mode !== 'managed' || draft.process?.family !== 'java') return undefined;
  const allowed = new Set(['name', 'runtimeId', 'config.platform', 'config.version', 'config.platformVersion', 'process.java.initialHeap', 'process.java.maximumHeap', 'process.java.args']);
  const next = structuredClone(draft);
  let changed = false;
  for (const field of description.groups.flatMap(group => group.fields)) {
    if (!allowed.has(field.key) || touched[field.key] || field.suggestedValue === undefined) continue;
    if (field.key.endsWith('.args') && Object.keys(touched).some(key => key.startsWith('process.') && key.endsWith('.args') && touched[key])) continue;
    const value = field.suggestedValue;
    if (field.key.endsWith('.args') ? !Array.isArray(value) || !value.every(item => typeof item === 'string') : typeof value !== 'string' || value.length === 0) continue;
    if (field.type === 'select' && (field.optionsStatus !== 'ready' || !field.options?.some(option => option.value === value))) continue;
    const parts = field.key.split('.');
    let target = /** @type {Record<string, unknown>} */ (/** @type {unknown} */ (next));
    let validParent = true;
    for (const key of parts.slice(0, -1)) {
      const child = target[key];
      if (!child || typeof child !== 'object') { validParent = false; break; }
      target = /** @type {Record<string, unknown>} */ (child);
    }
    const key = parts.at(-1);
    if (!key || !validParent) continue;
    const current = target[key];
    if (current !== undefined && current !== null && current !== '' && !(Array.isArray(current) && current.length === 0)) continue;
    if (JSON.stringify(current) === JSON.stringify(value)) continue;
    // All parent objects exist in a valid managed draft; never create arbitrary
    // source-provided paths or assign objects/functions from field descriptions.
    target[key] = structuredClone(value);
    changed = true;
  }
  return changed ? next : undefined;
}

/** A client-owned draft, not a backend wizard session. Every read channel shares
 * the generation fence; submission is deliberately not an ignorable read.
 * @param {OnboardingDraft} initial
 * @param {(state: ReturnType<typeof emptyState>) => void} publish
 */
export function createDraftSession(initial, publish) {
  let state = emptyState(initial, 0);
  const requests = new Map();
  const emit = () => publish(state);
  const frozen = () => state.status !== 'editing';
  function invalidateReads() { requests.clear(); }

  /** @param {() => Promise<Confirmation | null>} readAuthority */
  async function confirm(readAuthority) {
    if (state.checkingAuthority || state.status === 'initialized' || state.status !== 'uncertain') return undefined;
    state = { ...state, checkingAuthority: true };
    emit();
    try {
      const confirmation = await readAuthority();
      if (confirmation?.configuration.exists) {
        state = { ...state, status: 'initialized', confirmation, error: '' };
      } else if (confirmation === null) {
        state = { ...state, status: 'editing', confirmation: undefined };
      } else {
        state = { ...state, status: 'uncertain', error: 'Local authority needs attention. Check instance state before retrying.' };
      }
    } catch {
      state = { ...state, status: 'uncertain', error: 'Initialization outcome is unknown. Check instance state before retrying; do not resubmit.' };
    }
    state = { ...state, checkingAuthority: false };
    emit();
    return state.confirmation;
  }

  return {
    get state() { return state; },
    /** @param {OnboardingDraft} draft */
    reset(draft) {
      if (frozen()) return false;
      invalidateReads();
      state = emptyState(draft, state.generation + 1);
      emit();
      return true;
    },
    /** @param {OnboardingDraft} draft @param {string} [key] */
    choose(draft, key) {
      if (frozen()) return false;
      invalidateReads();
      state = { ...state, draft, generation: state.generation + 1, results: { inventory: state.results.inventory, describe: draft.kind === state.draft.kind ? state.results.describe : undefined }, pending: {}, errors: {}, error: '', descriptionCurrent: false, preview: null, touched: key ? { ...state.touched, [key]: true } : state.touched };
      emit();
      return true;
    },
    /** @param {OnboardingDraft} draft @param {string} key @param {boolean} [userInput] */
    edit(draft, key, userInput = true) {
      if (frozen()) return;
      // Keep the last presentation mounted while revalidating. It is no longer
      // submission authority. Inventory reads are independent of text edits.
      for (const channel of ['describe', 'preview', 'validation']) requests.delete(channel);
      state = { ...state, draft, descriptionCurrent: false, pending: { ...state.pending, describe: false, preview: false, validation: false }, errors: { ...state.errors, describe: '' }, touched: userInput ? { ...state.touched, [key]: true } : state.touched, error: '' };
      emit();
    },
    /** @param {string} channel @param {() => Promise<unknown>} operation */
    async query(channel, operation) {
      if (frozen()) return;
      const generation = state.generation;
      const request = {};
      let applied = false;
      requests.set(channel, request);
      state = { ...state, descriptionCurrent: channel === 'describe' ? false : state.descriptionCurrent, pending: { ...state.pending, [channel]: true }, errors: { ...state.errors, [channel]: '' } };
      emit();
      try {
        const value = await operation();
        if (generation !== state.generation || requests.get(channel) !== request || frozen()) return;
        state = { ...state, descriptionCurrent: channel === 'describe' ? true : state.descriptionCurrent, results: { ...state.results, [channel]: value } };
        applied = true;
      } catch (cause) {
        if (generation !== state.generation || requests.get(channel) !== request || frozen()) return;
        state = { ...state, errors: { ...state.errors, [channel]: cause instanceof Error ? cause.message : 'Unable to load draft data.' } };
      }
      if (generation !== state.generation || requests.get(channel) !== request || frozen()) return;
      state = { ...state, pending: { ...state.pending, [channel]: false } };
      emit();
      return applied;
    },
    /** @param {() => Promise<Confirmation>} commit @param {() => Promise<Confirmation | null>} readAuthority */
    async submit(commit, readAuthority) {
      if (frozen()) return undefined;
      invalidateReads();
      state = { ...state, status: 'submitting', error: '' };
      emit();
      try {
        const confirmation = await commit();
        state = { ...state, status: 'initialized', confirmation };
        emit();
        return confirmation;
      } catch (cause) {
        state = { ...state, status: 'uncertain', error: cause instanceof Error ? cause.message : 'Initialization failed.' };
        emit();
        return confirm(readAuthority);
      }
    },
    /** @param {() => Promise<Confirmation | null>} readAuthority */
    checkAuthority(readAuthority) { return confirm(readAuthority); },
    /** A later observed authority can invalidate publication of this exact
     * completed write, not the fact that it happened. Return to the existing
     * uncertain/read-authority path; never silently unlock resubmission.
     * @param {Confirmation} confirmation
     */
    invalidateConfirmation(confirmation) {
      if (state.status !== 'initialized' || state.confirmation !== confirmation) return false;
      invalidateReads();
      state = { ...state, generation: state.generation + 1, status: 'uncertain', confirmation: undefined, descriptionCurrent: false, pending: {}, checkingAuthority: false, error: 'Saved authority changed before confirmation. Check instance state before continuing.' };
      emit();
      return true;
    },
    dispose() { invalidateReads(); }
  };
}

/** @param {OnboardingDraft} draft @param {number} generation */
function emptyState(draft, generation) {
  return {
    draft, generation,
    status: /** @type {'editing' | 'submitting' | 'uncertain' | 'initialized'} */ ('editing'),
    results: /** @type {Record<string, unknown>} */ ({}),
    pending: /** @type {Record<string, boolean>} */ ({}),
    errors: /** @type {Record<string, string>} */ ({}),
    touched: /** @type {Record<string, boolean>} */ ({}),
    preview: null, navigation: 'details', error: '', checkingAuthority: false, descriptionCurrent: false,
    confirmation: /** @type {Confirmation | undefined} */ (undefined)
  };
}
