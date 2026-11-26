/** @typedef {import('#lib/onboarding.ts').OnboardingDraft} OnboardingDraft */
/** @typedef {import('#lib/api/rootlet.ts').BootstrapConfirmation} Confirmation */
/** @typedef {'managed' | 'existing-jar' | 'script' | 'exec'} LaunchMethod */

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
    : { family: /** @type {const} */ ('java'), java: { ...java, mode: /** @type {const} */ ('jar'), jar: '', unixArgsFile: null, windowsArgsFile: null } };
  return { ...common, process: kind === 'minecraft-java' ? process : { ...process, stop: { method: 'terminate', command: null, timeoutSeconds: 30 } }, runtimeId: 'auto' };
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
    /** @param {OnboardingDraft} draft @param {string} key */
    edit(draft, key) {
      if (frozen()) return;
      invalidateReads();
      state = { ...state, draft, results: { ...state.results, describe: undefined }, pending: {}, errors: { ...state.errors, describe: '' }, touched: { ...state.touched, [key]: true }, error: '' };
      emit();
    },
    /** @param {string} channel @param {() => Promise<unknown>} operation */
    async query(channel, operation) {
      if (frozen()) return;
      const generation = state.generation;
      const request = {};
      requests.set(channel, request);
      state = { ...state, pending: { ...state.pending, [channel]: true }, errors: { ...state.errors, [channel]: '' } };
      emit();
      try {
        const value = await operation();
        if (generation !== state.generation || requests.get(channel) !== request || frozen()) return;
        state = { ...state, results: { ...state.results, [channel]: value } };
      } catch (cause) {
        if (generation !== state.generation || requests.get(channel) !== request || frozen()) return;
        state = { ...state, errors: { ...state.errors, [channel]: cause instanceof Error ? cause.message : 'Unable to load draft data.' } };
      }
      if (generation !== state.generation || requests.get(channel) !== request || frozen()) return;
      state = { ...state, pending: { ...state.pending, [channel]: false } };
      emit();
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
    preview: null, navigation: 'details', error: '', checkingAuthority: false,
    confirmation: /** @type {Confirmation | undefined} */ (undefined)
  };
}
