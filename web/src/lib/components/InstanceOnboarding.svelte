<script lang="ts">
  import { goto } from '$app/navigation';
  import { getContext, onDestroy, untrack } from 'svelte';
  import { SvelteMap, SvelteSet } from 'svelte/reactivity';
  import { AlertTriangle, Box, Check, FileInput, Gamepad2, HardDrive, Rocket, Terminal, X } from '@lucide/svelte';
  import JavaRuntimeLibrary from '#components/JavaRuntimeLibrary.svelte';
  import { formatArguments, parseArguments } from '#lib/arguments.js';
  import {
    bootstrapInstance,
    describeOnboarding,
    getInstance,
    getInstanceConfiguration,
    getJavaInventory,
    getProviders,
    previewInstanceImport,
    saveInstanceDraft,
    type BootstrapConfirmation,
    type InstanceBootstrapRequest,
    type InstanceConfigurationDocument,
    type InstanceImportPreview,
    type JavaInventory
  } from '#lib/api/rootlet.ts';
  import {
    applyManagedSuggestions,
    changeOnboardingMethod,
    createDraftSession,
    deploymentMethods,
    draftMatchesConfiguration,
    importedOnboardingDraft,
    newOnboardingDraft,
    selectOnboardingDraft,
    type LaunchMethod
  } from '#lib/onboarding-draft.js';
  import { onboardingEntryPhase, transitionOnboarding } from '#lib/onboarding-flow.js';
  import type { OnboardingDescription, OnboardingDraft, OnboardingField, ProviderDescriptor } from '#lib/onboarding.ts';
  import { serverContextKey, type Diagnostic, type Instance, type Runtime, type ServerContext } from '#lib/rootlet.ts';
  import { ObsoleteReadError, isObsoleteReadError } from '#lib/api/client.ts';

  let { instance, runtime, loading, restart = false, initialImport, onRefresh, onConfigurationSaved, onGuidedInitialized, onDraftSaved }: {
    instance: Instance; runtime: Runtime; loading: boolean; restart?: boolean; initialImport?: InstanceImportPreview;
    onRefresh: () => Promise<void>; onConfigurationSaved: () => void;
    onGuidedInitialized: (confirmation: BootstrapConfirmation) => void;
    onDraftSaved: (confirmation: BootstrapConfirmation) => void;
  } = $props();

  const session = createDraftSession(newOnboardingDraft({ kind: '', method: 'script' }), (next) => { flow = next; });
  const { getServerEpoch, captureLiveRead } = getContext<ServerContext>(serverContextKey);
  let flow = $state.raw(session.state);
  let phaseOverride = $state<'hidden' | 'prompt' | 'detected' | 'guided'>();
  let providers = $state.raw<ProviderDescriptor[]>([]);
  let providerError = $state('');
  let argumentErrors = $state<Record<string, string>>({});
  let argumentText = $state<Record<string, string>>({});
  let started = false;
  let disposed = false;
  let describeTimer: ReturnType<typeof setTimeout> | undefined;
  let configuration = $state.raw<InstanceConfigurationDocument>();
  let loadingSaved = $state(false);
  let libraryOpen = $state(false);
  let imported = $state.raw<InstanceImportPreview>();
  let importLoading = $state(false);
  let importGeneration = 0;
  let submittedUpdate: { revision: string | null; draft: OnboardingDraft; updating: boolean } | undefined;
  let authorityConflict = $state(false);
  const rememberedSelections = new SvelteMap<string, OnboardingDraft>();
  const explicitLoaderPlatforms = new SvelteSet<string>();
  function loaderScope(value: OnboardingDraft) { return `${value.kind}:${String(value.config?.platform ?? '')}`; }

  const entryPhase = $derived(onboardingEntryPhase({ restart, loading, runtimeStatus: runtime.status, initializationState: instance.initialization.state, manifestExists: instance.initialization.manifestExists, manifestInspectError: instance.initialization.manifestInspectError }));
  const frozen = $derived(flow.status !== 'editing');
  const identityLocked = $derived(Boolean(configuration?.identityLocked || instance.configuration.identityLocked));
  const phase = $derived(frozen && flow.status !== 'initialized' ? 'guided' : runtime.status === 'offline' ? phaseOverride ?? entryPhase : 'hidden');
  const wizard = $derived(phase === 'guided');
  const prompt = $derived(phase === 'prompt');
  const draft = $derived(flow.draft);
  const method = $derived.by<LaunchMethod>(() => {
    if (draft.setup?.mode === 'managed') return 'managed';
    if (draft.process?.family === 'script') return 'script';
    if (draft.process?.family === 'exec') return 'exec';
    return 'existing-jar';
  });
  const usesJava = $derived(draft.process?.family === 'java');
  const description = $derived(flow.results.describe as OnboardingDescription | undefined);
  const inventory = $derived(flow.results.inventory as JavaInventory | undefined);
  const supported = $derived(providers.some((provider) => provider.kind === draft.kind) && ['minecraft-java', 'generic-java', 'generic-server'].includes(draft.kind));
  const games = $derived(providers.filter((provider) => provider.kind !== 'generic-java'));
  const gameFields = $derived(description?.groups.flatMap((group) => group.fields).filter((field) => ['config.platform', 'config.version', 'config.platformVersion'].includes(field.key)) ?? []);
  const java = $derived(draft.process?.family === 'java' ? draft.process.java : undefined);
  const argsKey = $derived(`process.${draft.process?.family ?? 'exec'}.args`);
  const argumentKeys = $derived([argsKey, ...(usesJava ? ['process.java.jvmArgs'] : []), ...(draft.setup?.mode === 'hook' ? ['setup.hook.args'] : [])]);
  const inputError = $derived(argumentKeys.map(key => argumentErrors[key]).filter(Boolean).join(' '));
  const validRuntimes = $derived(inventory?.runtimes.filter((candidate) => candidate.valid) ?? []);
  const validationIssues = $derived.by<Diagnostic[]>(() => {
    const issues: Diagnostic[] = [];
    for (const path of argumentKeys) {
      if (argumentErrors[path]) issues.push({ path, message: argumentErrors[path], code: 'invalid-arguments', severity: 'error' });
    }
    if (flow.descriptionCurrent && description) {
      issues.push(...description.diagnostics);
      for (const path of description.missingParameters) {
        if (!issues.some(issue => issue.path === path)) {
          const label = description.groups.flatMap(group => group.fields).find(field => field.key === path)?.label ?? path;
          issues.push({ path, message: `${label} is required.`, code: 'missing-parameter', severity: 'error' });
        }
      }
    }
    return issues;
  });
  const catalogUnavailable = $derived(description?.catalog?.state === 'unavailable');
  const validationProblem = $derived(flow.errors.describe || (catalogUnavailable ? description?.catalog?.message || 'Version catalog is unavailable. Retry.' : '') || validationIssues[0]?.message);
  const dialogTitle = $derived.by(() => {
    if (prompt) return 'Initialize this Instance?';
    if (wizard) return configuration?.exists ? 'Edit this Instance' : 'Create this Instance';
    return 'Existing Instance detected';
  });
  const validationHeading = $derived.by(() => {
    if (validationProblem) return 'Check your settings';
    if (frozen) return 'Saving Instance…';
    if (flow.descriptionCurrent && description?.canSubmit) return 'Ready to save';
    return 'Checking parameters…';
  });
  const methodHelp = $derived.by(() => {
    if (!draft.kind) return 'Choose a game to see its deployment methods.';
    if (method === 'managed') {
      return imported
        ? 'Prepare verified provider output using your imported parameters. Review memory for this machine.'
        : 'Prepare verified provider output. Untouched fields use provider recommendations; review memory for this machine.';
    }
    if (method === 'existing-jar') {
      return java?.mode === 'argfile'
        ? 'Use the imported Java argument files for this server.'
        : 'Launch this server from an existing JAR.';
    }
    if (method === 'script') return 'Run an explicitly selected Unix or Windows launcher.';
    return 'Run one executable directly without a shell command string.';
  });

  onDestroy(() => { disposed = true; clearTimeout(describeTimer); session.dispose(); });

  function attachDialog(node: HTMLDialogElement) {
    node.showModal();
    // Initialization must not make the dialog attachment depend on form input.
    untrack(() => {
      if (!started) {
        started = true;
        void loadProviders();
        if (instance.configuration.exists) void loadSavedDraft();
        else if (initialImport) applyImport(initialImport);
        else refreshDraftData();
      }
    });
    return () => node.close();
  }

  async function loadProviders() {
    try {
      const result = await getProviders();
      if (!disposed) { providers = result.providers; providerError = ''; }
    } catch (cause) {
      if (!disposed) providerError = cause instanceof Error ? cause.message : 'Unable to load providers.';
    }
  }

  // Complete snapshot loads discard presentation from the previous draft.
  // Ordinary edits and selections deliberately do not call this reset.
  function resetDraftPresentation() {
    rememberedSelections.clear();
    explicitLoaderPlatforms.clear();
    argumentText = {};
    argumentErrors = {};
    providerError = '';
    submittedUpdate = undefined;
    authorityConflict = false;
  }

  function transferServerArgumentInput(fromKey: string, toKey: string) {
    const text = argumentText[fromKey];
    if (text !== undefined) argumentText[toKey] = text;
    argumentErrors[toKey] = argumentErrors[fromKey] ?? '';
  }

  async function loadSavedDraft() {
    if (frozen) return;
    loadingSaved = true;
    try {
      const saved = await getInstanceConfiguration();
      if (disposed) return;
      configuration = saved;
      if (saved.state !== 'valid' || !saved.definition || !saved.local) throw new Error('The saved Instance configuration needs attention.');
      const value: OnboardingDraft = { ...structuredClone(saved.definition), ...(saved.local.java ? { runtimeId: saved.local.java.runtime } : {}) };
      session.reset(value);
      imported = undefined;
      resetDraftPresentation();
      refreshDraftData();
    } catch (cause) {
      if (!disposed) providerError = cause instanceof Error ? cause.message : 'Unable to load the saved Instance.';
    } finally { if (!disposed) loadingSaved = false; }
  }

  function transition(event: 'start-guided' | 'back-to-detected' | 'dismiss' | 'complete') {
    if (frozen && event !== 'complete') return;
    importGeneration++;
    importLoading = false;
    phaseOverride = transitionOnboarding(phase, event);
  }

  async function refreshDescription() {
    clearTimeout(describeTimer);
    const snapshot = structuredClone(session.state.draft);
    if (!snapshot.kind) return;
    const declaration = Boolean(imported);
    const applied = await session.query('describe', () => describeOnboarding(snapshot, declaration));
    if (!applied || disposed || frozen || identityLocked || loadingSaved || configuration?.exists || imported || !session.state.descriptionCurrent) return;
    const current = session.state.results.describe as OnboardingDescription;
    const suggested = applyManagedSuggestions(session.state.draft, current, { ...session.state.touched, 'config.platformVersion': explicitLoaderPlatforms.has(loaderScope(session.state.draft)) });
    if (suggested) {
      session.edit(suggested, 'provider-suggestions', false);
      void refreshDescription();
    }
  }

  function scheduleDescription() {
    clearTimeout(describeTimer);
    describeTimer = setTimeout(refreshDescription, 200);
  }

  function refreshDraftData() {
    refreshDescription();
    if (usesJava && (method === 'existing-jar' || configuration?.exists)) void session.query('inventory', getJavaInventory);
  }

  function selectDraft(kind: string, platform?: string, nextMethod?: LaunchMethod) {
    if (frozen || identityLocked || loadingSaved) return false;
    clearTimeout(describeTimer);
    const available = deploymentMethods(kind);
    const canKeepMethod = kind === draft.kind || available.includes(method);
    const selectedMethod = nextMethod ?? (canKeepMethod ? method : 'script');
    // Hiding a normal creation choice does not rewrite an already saved/imported
    // external launch contract when its other fields are edited.
    if (!available.includes(selectedMethod) && !(kind === draft.kind && selectedMethod === method && nextMethod === undefined)) return false;
    const currentKey = `${draft.kind}:${method}`;
    rememberedSelections.set(currentKey, structuredClone(draft));
    rememberedSelections.set(`${currentKey}:${String(draft.config?.platform ?? '')}`, structuredClone(draft));
    if (usesJava) rememberedSelections.set(`${draft.kind}:java`, structuredClone(draft));
    const targetKey = `${kind}:${selectedMethod}${platform === undefined ? '' : `:${platform}`}`;
    const javaSeed = rememberedSelections.get(`${kind}:java`);
    let remembered = rememberedSelections.get(targetKey);
    if (!remembered && platform === undefined && javaSeed && (selectedMethod === 'managed' || selectedMethod === 'existing-jar')) {
      remembered = changeOnboardingMethod(javaSeed, selectedMethod);
    }
    const nextDraft = selectOnboardingDraft(draft, { kind, method: selectedMethod, platform }, remembered);
    if (draft.setup?.mode === 'hook' && kind === draft.kind && selectedMethod !== 'managed') nextDraft.setup = structuredClone(draft.setup);
    if (!configuration?.exists && nextDraft.process?.family === 'java') {
      // New Managed deployments are automatic, not silently pinned to the JAR's
      // selection. Remember that explicit JAR choice for the return journey.
      if (selectedMethod === 'managed') nextDraft.runtimeId = 'auto';
      else if (remembered?.runtimeId != null) nextDraft.runtimeId = remembered.runtimeId;
      else if (method === 'managed') nextDraft.runtimeId = 'auto';
      else nextDraft.runtimeId = draft.runtimeId ?? 'auto';
    }
    if (!configuration?.exists && !imported && kind === draft.kind && platform !== undefined && platform !== draft.config?.platform && nextDraft.config) {
      // Recommendations may follow an explicit dependency change, but a value
      // chosen/cleared by the user stays pinned. Background refresh never does this.
      if (!flow.touched['config.version']) delete nextDraft.config.version;
      if (!explicitLoaderPlatforms.has(loaderScope(nextDraft))) delete nextDraft.config.platformVersion;
    }
    transferServerArgumentInput(argsKey, `process.${nextDraft.process?.family}.args`);
    if (!session.choose(nextDraft, platform !== undefined ? 'config.platform' : kind !== draft.kind ? 'kind' : 'method')) return false;
    phaseOverride = 'guided';
    refreshDraftData();
    return true;
  }

  function selectLaunchMethod(next: LaunchMethod) {
    if (frozen || !draft.kind || next === method || !deploymentMethods(draft.kind).includes(next)) return;
    selectDraft(draft.kind, undefined, next);
  }

  const editable = new Set(['name', 'runtimeId', 'config.platform', 'config.version', 'config.platformVersion', 'setup.managed.installer', 'setup.hook.unix', 'setup.hook.windows', 'setup.hook.args', 'setup.hook.timeoutSeconds', 'process.java.initialHeap', 'process.java.maximumHeap', 'process.java.jar', 'process.java.unixArgsFile', 'process.java.windowsArgsFile', 'process.java.jvmArgs', 'process.java.args', 'process.script.unix', 'process.script.windows', 'process.script.args', 'process.exec.command', 'process.exec.args', 'process.stop', 'process.stop.command', 'process.stop.timeoutSeconds']);
  function changeField(key: string, value: unknown, rawText?: string) {
    if (frozen || identityLocked || loadingSaved || !editable.has(key)) return;
    const next = structuredClone(draft);
    if (!configuration?.exists && !imported && key === 'config.version' && value !== draft.config?.version && !explicitLoaderPlatforms.has(loaderScope(draft)) && next.config) delete next.config.platformVersion;
    let target = next as unknown as Record<string, unknown>;
    const parts = key.split('.');
    for (const part of parts.slice(0, -1)) {
      const child = target[part];
      if (!child || typeof child !== 'object') return;
      target = child as Record<string, unknown>;
    }
    target[parts.at(-1)!] = value;
    session.edit(next, key);
    if (Array.isArray(value)) argumentText[key] = rawText ?? formatArguments(value);
    argumentErrors[key] = '';
    scheduleDescription();
  }

  function valueAt(key: string): unknown {
    return key.split('.').reduce<unknown>((value, part) => value && typeof value === 'object' ? (value as Record<string, unknown>)[part] : undefined, draft);
  }

  function issueId(path: string) { return `onboarding-error-${path.replace(/[^a-zA-Z0-9_-]/g, '-')}`; }
  function hasIssue(path: string) { return validationIssues.some(issue => issue.path === path); }
  function focusIssue(path: string) {
    const dialog = document.getElementById('onboarding-title')?.closest('dialog');
    const controls = Array.from(dialog?.querySelectorAll<HTMLElement>('[data-field]') ?? []).filter(control => !control.matches(':disabled'));
    const errorControl = document.getElementById(issueId(path))?.closest('label')?.querySelector<HTMLElement>('[data-field]:not(:disabled)');
    const target = controls.find(control => control.dataset.field === path) ?? errorControl ?? controls.find(control => control.dataset.field?.startsWith(`${path}.`) || path.startsWith(`${control.dataset.field}.`));
    target?.scrollIntoView({ block: 'center', behavior: 'instant' });
    target?.focus({ preventScroll: true });
  }

  function changeArguments(key: string, text: string) {
    argumentText[key] = text;
    try { changeField(key, parseArguments(text), text); }
    catch (cause) {
      clearTimeout(describeTimer);
      session.edit(draft, key);
      argumentErrors[key] = cause instanceof Error ? cause.message : 'Invalid arguments.';
    }
  }

  function changeGameField(field: OnboardingField, value: string) {
    if (field.key === 'config.platformVersion') explicitLoaderPlatforms.add(loaderScope(draft));
    if (field.key === 'config.platform' && draft.config?.platform !== value) return selectDraft(draft.kind, value);
    if (valueAt(field.key) !== value) changeField(field.key, value || null);
    return true;
  }

  function changeStop(method: string) {
    changeField('process.stop', method === 'stdin' ? { method, command: '', timeoutSeconds: 30 } : method === 'terminate' ? { method, command: null, timeoutSeconds: 30 } : { method, command: null, timeoutSeconds: null });
  }

  async function readAuthority(): Promise<BootstrapConfirmation | null> {
    const scope = captureLiveRead();
    const configuration = await getInstanceConfiguration(scope);
    if (!scope.isCurrent()) throw new ObsoleteReadError();
    if (configuration.state === 'absent' && !configuration.exists) return null;
    if (configuration.state !== 'valid' || !configuration.exists) throw new Error('Local authority needs attention.');
    if (submittedUpdate && (configuration.revision === submittedUpdate.revision || !draftMatchesConfiguration(submittedUpdate.draft, configuration))) {
      authorityConflict = true;
      return null;
    }
    // A failed readiness refresh cannot undo confirmed local authority.
    const refreshed = await getInstance(false, scope).catch((cause) => {
      if (!scope.isCurrent() || isObsoleteReadError(cause)) throw new ObsoleteReadError();
      return undefined;
    });
    if (!scope.isCurrent()) throw new ObsoleteReadError();
    return { configuration, readiness: refreshed?.readiness ?? null, writeSourceEpoch: getServerEpoch() };
  }

  async function finish(confirmation: BootstrapConfirmation | undefined) {
    if (!confirmation) return;
    const current = (value: BootstrapConfirmation) => {
      const known = instance.configuration.revision;
      return Boolean(value.writeSourceEpoch && value.writeSourceEpoch === getServerEpoch() && (!known || known === value.configuration.revision || known === submittedUpdate?.revision));
    };
    if (!current(confirmation)) {
      session.invalidateConfirmation(confirmation);
      const canonical = await session.checkAuthority(readAuthority);
      if (!canonical || !current(canonical)) {
        if (canonical) session.invalidateConfirmation(canonical);
        authorityConflict = true;
        providerError = 'Rootlet reconnected after saving. Reload the saved Instance before continuing.';
        const scope = captureLiveRead();
        const latest = await getInstanceConfiguration(scope).catch(() => undefined);
        if (!disposed && scope.isCurrent() && latest) configuration = latest;
        refreshDraftData();
        await onRefresh();
        return;
      }
      confirmation = canonical;
    }
    transition('complete');
    onConfigurationSaved();
    if (submittedUpdate?.updating) onDraftSaved(confirmation);
    else onGuidedInitialized(confirmation);
    await onRefresh();
  }

  async function createFromWizard() {
    if (!supported || !flow.descriptionCurrent || !description?.canSubmit || flow.pending.describe || inputError || frozen || identityLocked || loadingSaved || (instance.configuration.exists && !configuration?.revision)) return;
    const snapshot = structuredClone(draft);
    authorityConflict = false;
    submittedUpdate = { revision: configuration?.revision ?? null, draft: snapshot, updating: Boolean(configuration?.revision) };
    const update = submittedUpdate;
    const serverEpoch = getServerEpoch();
    let request: InstanceBootstrapRequest;
    if (imported?.source === 'root') {
      request = { source: 'root', draft: snapshot, manifestRevision: imported.manifestRevision ?? '' };
    } else if (imported) {
      request = { source: 'upload', draft: snapshot };
    } else {
      request = { source: 'guided', draft: snapshot };
    }
    const saveDraft = async () => {
      const saved = update.updating && update.revision ? await saveInstanceDraft(update.revision, snapshot) : await bootstrapInstance(request);
      if (!serverEpoch || saved.writeSourceEpoch !== serverEpoch || serverEpoch !== getServerEpoch()) {
        const current = await readAuthority();
        if (!current) throw new Error('Rootlet reconnected after saving; the latest Instance needs review.');
        return current;
      }
      return saved;
    };
    await finish(await session.submit(saveDraft, readAuthority));
  }

  function applyImport(preview: InstanceImportPreview) {
    if (frozen || instance.configuration.exists) return;
    clearTimeout(describeTimer);
    imported = preview;
    session.reset(importedOnboardingDraft(preview.definition));
    resetDraftPresentation();
    phaseOverride = 'guided';
    refreshDraftData();
  }

  async function importDetectedManifest() {
    if (frozen || importLoading || instance.configuration.exists) return;
    const generation = ++importGeneration;
    importLoading = true;
    providerError = '';
    try {
      const preview = await previewInstanceImport({ source: 'root' });
      if (!disposed && generation === importGeneration) applyImport(preview);
    } catch (cause) {
      if (!disposed && generation === importGeneration) providerError = cause instanceof Error ? cause.message : 'Unable to read instance.toml.';
    } finally { if (!disposed && generation === importGeneration) importLoading = false; }
  }

  function beginGuidedSetup() {
    transition('start-guided');
    if (!instance.configuration.exists) refreshDraftData();
  }

  function updateInventory(value: JavaInventory) {
    if (!disposed && !frozen) void session.query('inventory', async () => value);
  }
</script>

{#snippet fieldIssues(path: string, group?: string, hint?: string)}
    <span class="field-feedback field-error" id={issueId(path)}>
      {#each validationIssues.filter(issue => issue.path === path) as issue, index (`${issue.code}:${index}`)}<small>{issue.message}</small>{/each}
      {#if group}<span id={issueId(group)}>{#each validationIssues.filter(issue => issue.path === group) as issue, index (`${issue.code}:${index}`)}<small>{issue.message}</small>{/each}</span>{/if}
      {#if hint}<small class="field-hint">{hint}</small>{/if}
    </span>
{/snippet}

{#snippet runtimePicker()}
  <div class="runtime-field">
    <label for="onboarding-runtime">Java runtime</label>
    <div class="runtime-control">
      <select id="onboarding-runtime" data-field="runtimeId" aria-label="Runtime" aria-invalid={hasIssue('runtimeId')} aria-describedby={issueId('runtimeId')} value={draft.runtimeId ?? 'auto'} onchange={(event) => changeField('runtimeId', event.currentTarget.value)}>
        <option value="auto">Auto</option>
        {#if draft.runtimeId && draft.runtimeId !== 'auto' && !validRuntimes.some(candidate => candidate.id === draft.runtimeId)}<option value={draft.runtimeId}>{draft.runtimeId} · selected</option>{/if}
        {#each validRuntimes as candidate (candidate.id)}<option value={candidate.id}>{candidate.displayName} · Java {candidate.major ?? '?'}</option>{/each}
      </select>
      <button type="button" class="manage-runtimes" aria-label="Manage Java runtimes" title="Open Java runtime library" onclick={() => libraryOpen = true}><HardDrive size={16} /></button>
    </div>
    {@render fieldIssues('runtimeId', undefined, flow.errors.inventory || (flow.pending.inventory ? 'Scanning Java runtimes…' : undefined))}
  </div>
{/snippet}

{#if phase !== 'hidden'}
  <dialog {@attach attachDialog} aria-labelledby="onboarding-title" oncancel={(event) => { event.preventDefault(); transition('dismiss'); }}>
    <div class="shell">
      <header>
        <div class="mark"><Rocket size={21} /></div>
        <div><span>INSTANCE DEFINITION</span>
          <h2 id="onboarding-title">{dialogTitle}</h2>
          <p>{prompt ? 'Rootlet needs an Instance definition before it can prepare or launch a server.' : 'Saving the Instance does not run setup or start the server. Settings remain editable until setup or execution begins.'}</p>
        </div>
        <button type="button" class="close" disabled={frozen} aria-label="Continue to console without setup" onclick={() => transition('dismiss')}><X size={17} /></button>
      </header>
      <div class="validation-slot">
        {#if wizard && draft.kind && !identityLocked}
          <div class={['validation-summary', { invalid: Boolean(validationProblem) }]} role="status" aria-live="polite">
            <div class="summary-copy"><strong>{validationHeading}</strong>
              <small>{validationProblem || (flow.descriptionCurrent && description?.canSubmit ? 'Review the values below, then save the Instance.' : 'Loading provider options and validating the current input.')}</small>
            </div>
            <div class="summary-action">{#if flow.errors.describe || catalogUnavailable}<button type="button" disabled={frozen} onclick={refreshDescription}>Retry</button>
            {:else if validationIssues[0]}<button type="button" disabled={frozen} onclick={() => focusIssue(validationIssues[0].path)}>Review issue</button>{/if}</div>
          </div>
        {/if}
      </div>
      <div class="body">
        {#if flow.error || providerError}<div class="message error" role="alert"><AlertTriangle size={16} /><span>{flow.error || providerError}</span></div>{/if}
        {#if loadingSaved}<p class="note">Loading saved Instance configuration…</p>{/if}
        {#if authorityConflict}<p class="note">The saved Instance does not match this submission. Your unsaved input is preserved.</p>{/if}
        {#if flow.error && (configuration?.exists || authorityConflict) && !frozen}<button type="button" onclick={loadSavedDraft}>Reload saved Instance</button>{/if}
        {#if flow.status === 'uncertain'}<div class="message" role="status">The request may already have initialized this Instance. Switching and resubmission are frozen.<button type="button" disabled={flow.checkingAuthority} onclick={async () => finish(await session.checkAuthority(readAuthority))}>Check instance state</button></div>{/if}
        {#if prompt}
          <div class="detected-card"><Rocket size={24} /><div><strong>Set up a game server in this managed root</strong><span>You can review the Console first and return when ready.</span></div></div>
        {:else if !wizard}
          <div class="detected-card"><FileInput size={23} /><div><strong>instance.toml</strong><span>{instance.initialization.manifestInspectError || (instance.initialization.manifestValid ? 'Declaration detected and ready to review.' : 'The declaration needs attention before import.')}</span></div>{#if instance.initialization.manifestValid}<Check size={18} />{/if}</div>
          {#each instance.initialization.manifestDiagnostics as diagnostic, index (`${diagnostic.path}:${index}`)}<div class="diagnostic"><strong>{diagnostic.path}</strong><span>{diagnostic.message}</span></div>{/each}
          <p class="note">{instance.configuration.exists ? 'The saved Instance remains authoritative. It can be changed until setup or execution starts.' : 'Importing creates .rootlet/instance.json. The TOML remains an optional declaration source.'}</p>
        {:else if identityLocked}
          <div class="message">Setup or execution has already started, so identity and platform are fixed. Name, memory, arguments and runtime settings remain editable in Instance settings.</div>
          <button type="button" onclick={() => { transition('dismiss'); void goto('/instance?action=configuration&section=launch'); }}>Edit Instance settings</button>
        {:else}
          {#if imported}<p class="note">Imported parameters are loaded for review. Nothing has been created yet; Create Instance saves your edited values without changing the declaration.</p>{/if}
          <fieldset disabled={frozen || loadingSaved}>
            <section><h3>1 · Game</h3><label>Game<select data-field="kind" aria-label="Game" value={draft.kind} onchange={(event) => { if (!selectDraft(event.currentTarget.value)) event.currentTarget.value = draft.kind; }}><option value="" disabled>Choose a game</option>{#if draft.kind && !games.some((provider) => provider.kind === draft.kind)}<option value={draft.kind}>{draft.kind}</option>{/if}{#each games as provider (provider.kind)}<option value={provider.kind}>{provider.kind === 'generic-server' ? 'Other / Generic server' : provider.label}</option>{/each}</select></label>
              {#if draft.kind && !supported}<p class="field-error">{providerError || 'Load a supported game provider before initializing.'}</p>{/if}
            </section>
            <section><h3>2 · Deployment method</h3><div class="method-grid">
              {#if draft.kind === 'minecraft-java'}
                 <button type="button" aria-label="Managed server" aria-pressed={method === 'managed'} class={{ active: method === 'managed' }} onclick={() => selectLaunchMethod('managed')}><Box size={16} /><strong>Managed</strong></button>
                 <button type="button" aria-label="Existing server JAR" aria-pressed={method === 'existing-jar'} class={{ active: method === 'existing-jar' }} onclick={() => selectLaunchMethod('existing-jar')}><Gamepad2 size={16} /><strong>JAR</strong></button>
              {/if}
               <button type="button" disabled={!draft.kind} aria-pressed={Boolean(draft.kind) && method === 'script'} class={{ active: Boolean(draft.kind) && method === 'script' }} onclick={() => selectLaunchMethod('script')}><FileInput size={16} /><strong>Script</strong></button>
               {#if draft.kind !== 'minecraft-java'}<button type="button" disabled={!draft.kind} aria-pressed={Boolean(draft.kind) && method === 'exec'} class={{ active: Boolean(draft.kind) && method === 'exec' }} onclick={() => selectLaunchMethod('exec')}><Terminal size={16} /><strong>Executable</strong></button>{/if}
              </div><p class="method-help">{methodHelp}</p></section>
            {#if draft.kind}
            <section><h3>3 · Launch details</h3><div class="fields">
              <label>Name<input data-field="name" aria-invalid={hasIssue('name')} aria-describedby={issueId('name')} value={draft.name ?? ''} oninput={(event) => changeField('name', event.currentTarget.value || null)} />{@render fieldIssues('name')}</label>
              {#each gameFields as field (field.key)}
                <label>{field.label}
                  {#if field.type === 'select' && (!imported || field.key === 'config.platform')}
                    <select data-field={field.key} aria-label={field.label} aria-invalid={hasIssue(field.key)} aria-describedby={issueId(field.key)} value={String(valueAt(field.key) ?? '')} disabled={field.optionsStatus === 'unavailable' || field.optionsStatus === 'needs-input' || (field.key === 'config.platformVersion' && !flow.descriptionCurrent)} onchange={(event) => { if (!changeGameField(field, event.currentTarget.value)) event.currentTarget.value = String(valueAt(field.key) ?? ''); }}><option value="">Choose {field.label.toLowerCase()}</option>{#if valueAt(field.key) && !field.options?.some((option) => option.value === valueAt(field.key))}<option value={String(valueAt(field.key))}>{String(valueAt(field.key))} · selected</option>{/if}{#each field.options ?? [] as option (String(option.value))}<option value={String(option.value)}>{option.label}</option>{/each}</select>
                  {:else}<input data-field={field.key} aria-invalid={hasIssue(field.key)} aria-describedby={issueId(field.key)} value={String(valueAt(field.key) ?? '')} oninput={(event) => changeGameField(field, event.currentTarget.value)} />{/if}
                   {@render fieldIssues(field.key, field.key === 'config.platform' ? 'config' : undefined, !imported && field.optionsStatus === 'needs-input' ? `First provide ${field.needs?.join(', ')}.` : undefined)}
                </label>
              {/each}
              {#if java}
                <label>Initial RAM<input data-field="process.java.initialHeap" aria-invalid={hasIssue('process.java.initialHeap')} aria-describedby={issueId('process.java.initialHeap')} value={java.initialHeap ?? ''} placeholder="Optional, e.g. 1G" oninput={(event) => changeField('process.java.initialHeap', event.currentTarget.value || null)} />{@render fieldIssues('process.java.initialHeap')}</label>
                <label>Maximum RAM<input data-field="process.java.maximumHeap" aria-invalid={hasIssue('process.java.maximumHeap')} aria-describedby={issueId('process.java.maximumHeap')} value={java.maximumHeap ?? ''} placeholder="Optional, e.g. 4G" oninput={(event) => changeField('process.java.maximumHeap', event.currentTarget.value || null)} />{@render fieldIssues('process.java.maximumHeap')}</label>
                {#if method === 'existing-jar'}
                  {#if java.mode === 'argfile'}
                    <label>Unix argument file<input data-field="process.java.unixArgsFile" aria-invalid={hasIssue('process.java.unixArgsFile') || hasIssue('process.java')} aria-describedby={issueId('process.java.unixArgsFile')} value={java.unixArgsFile ?? ''} oninput={(event) => changeField('process.java.unixArgsFile', event.currentTarget.value || null)} />{@render fieldIssues('process.java.unixArgsFile')}</label>
                    <label>Windows argument file<input data-field="process.java.windowsArgsFile" aria-invalid={hasIssue('process.java.windowsArgsFile') || hasIssue('process.java')} aria-describedby={issueId('process.java.windowsArgsFile')} value={java.windowsArgsFile ?? ''} oninput={(event) => changeField('process.java.windowsArgsFile', event.currentTarget.value || null)} />{@render fieldIssues('process.java.windowsArgsFile')}</label>
                  {:else}
                  <label>Server JAR<input data-field="process.java.jar" aria-invalid={hasIssue('process.java.jar') || hasIssue('process.java')} aria-describedby={`${issueId('process.java.jar')} ${issueId('process.java')}`} placeholder="server.jar" value={java.jar ?? ''} oninput={(event) => changeField('process.java.jar', event.currentTarget.value)} />{@render fieldIssues('process.java.jar')}</label>
                  {/if}
                  {@render runtimePicker()}
                {/if}
                 <label class="wide">JVM arguments<input data-field="process.java.jvmArgs" aria-invalid={hasIssue('process.java.jvmArgs') || hasIssue('process.java')} aria-describedby={`${issueId('process.java.jvmArgs')} ${issueId('process.java')}`} value={argumentText['process.java.jvmArgs'] ?? formatArguments(java.jvmArgs)} oninput={(event) => changeArguments('process.java.jvmArgs', event.currentTarget.value)} />{@render fieldIssues('process.java.jvmArgs', 'process.java')}</label>
              {:else if draft.process?.family === 'script'}
                 <label>Unix script<input data-field="process.script.unix" aria-invalid={hasIssue('process.script') || hasIssue('process.script.unix')} aria-describedby={`${issueId('process.script')} ${issueId('process.script.unix')}`} value={draft.process.script.unix ?? ''} oninput={(event) => changeField('process.script.unix', event.currentTarget.value || null)} />{@render fieldIssues('process.script.unix', 'process.script')}</label>
                <label>Windows script<input data-field="process.script.windows" aria-invalid={hasIssue('process.script') || hasIssue('process.script.windows')} aria-describedby={`${issueId('process.script')} ${issueId('process.script.windows')}`} value={draft.process.script.windows ?? ''} oninput={(event) => changeField('process.script.windows', event.currentTarget.value || null)} />{@render fieldIssues('process.script.windows')}</label>
              {:else if draft.process?.family === 'exec'}
                 <label class="wide">Executable command or relative path<input data-field="process.exec.command" aria-invalid={hasIssue('process.exec.command') || hasIssue('process.exec')} aria-describedby={issueId('process.exec.command')} value={draft.process.exec.command} oninput={(event) => changeField('process.exec.command', event.currentTarget.value)} />{@render fieldIssues('process.exec.command', 'process.exec')}</label>
              {/if}
              <label class="wide">Server arguments<input data-field={argsKey} aria-invalid={hasIssue(argsKey)} aria-describedby={issueId(argsKey)} value={argumentText[argsKey] ?? formatArguments((valueAt(argsKey) as string[]) ?? [])} oninput={(event) => changeArguments(argsKey, event.currentTarget.value)} /><small>Quote values containing spaces. No shell expansion is performed.</small>{@render fieldIssues(argsKey)}</label>
              {#if draft.process?.stop}
                 <label>Stop method<select data-field="process.stop.method" aria-invalid={hasIssue('process.stop.method') || hasIssue('process.stop')} aria-describedby={issueId('process.stop.method')} value={draft.process.stop.method} onchange={(event) => changeStop(event.currentTarget.value)}><option value="stdin">stdin command</option><option value="terminate">Terminate</option><option value="kill">Kill immediately</option></select>{@render fieldIssues('process.stop.method', 'process.stop')}</label>
                {#if draft.process.stop.method === 'stdin'}<label>Stop command<input data-field="process.stop.command" aria-invalid={hasIssue('process.stop.command')} aria-describedby={issueId('process.stop.command')} value={draft.process.stop.command} oninput={(event) => changeField('process.stop.command', event.currentTarget.value)} />{@render fieldIssues('process.stop.command')}</label>{/if}
                {#if draft.process.stop.method !== 'kill'}<label>Stop timeout seconds<input data-field="process.stop.timeoutSeconds" aria-invalid={hasIssue('process.stop.timeoutSeconds')} aria-describedby={issueId('process.stop.timeoutSeconds')} type="number" min="1" value={draft.process.stop.timeoutSeconds} oninput={(event) => changeField('process.stop.timeoutSeconds', Number(event.currentTarget.value))} />{@render fieldIssues('process.stop.timeoutSeconds')}</label>{/if}
              {/if}
             </div></section>
             {#if draft.setup?.mode === 'hook'}
               <section><h3>Imported setup hook</h3><div class="fields">
                 <label>Unix setup hook<input data-field="setup.hook.unix" aria-invalid={hasIssue('setup.hook.unix')} aria-describedby={issueId('setup.hook.unix')} value={draft.setup.hook.unix ?? ''} oninput={(event) => changeField('setup.hook.unix', event.currentTarget.value || null)} />{@render fieldIssues('setup.hook.unix', 'setup.hook')}</label>
                 <label>Windows setup hook<input data-field="setup.hook.windows" aria-invalid={hasIssue('setup.hook.windows')} aria-describedby={issueId('setup.hook.windows')} value={draft.setup.hook.windows ?? ''} oninput={(event) => changeField('setup.hook.windows', event.currentTarget.value || null)} />{@render fieldIssues('setup.hook.windows')}</label>
                 <label class="wide">Setup hook arguments<input data-field="setup.hook.args" aria-invalid={hasIssue('setup.hook.args')} aria-describedby={issueId('setup.hook.args')} value={argumentText['setup.hook.args'] ?? formatArguments(draft.setup.hook.args)} oninput={(event) => changeArguments('setup.hook.args', event.currentTarget.value)} />{@render fieldIssues('setup.hook.args')}</label>
                 <label>Setup hook timeout seconds<input data-field="setup.hook.timeoutSeconds" type="number" min="1" aria-invalid={hasIssue('setup.hook.timeoutSeconds')} aria-describedby={issueId('setup.hook.timeoutSeconds')} value={draft.setup.hook.timeoutSeconds} oninput={(event) => changeField('setup.hook.timeoutSeconds', Number(event.currentTarget.value))} />{@render fieldIssues('setup.hook.timeoutSeconds')}</label>
               </div></section>
             {:else if imported && draft.setup?.mode === 'managed'}
               <section><h3>Imported setup</h3><label>Bundled installer (optional)<input data-field="setup.managed.installer" aria-invalid={hasIssue('setup.managed.installer')} aria-describedby={issueId('setup.managed.installer')} value={draft.setup.managed.installer ?? ''} oninput={(event) => changeField('setup.managed.installer', event.currentTarget.value || null)} />{@render fieldIssues('setup.managed.installer')}</label></section>
             {/if}
              {#if usesJava && method !== 'existing-jar' && configuration?.exists}<section><h3>4 · Java runtime</h3>{@render runtimePicker()}</section>{/if}
            {:else}<p class="note">Select a game first, then choose how to deploy it.</p>{/if}
          </fieldset>
          {#if flow.pending.describe}<p class="note" aria-live="polite">Checking parameters and provider options…</p>{/if}
          {#if flow.errors.describe}<div class="message error" role="alert">{flow.errors.describe}</div>{/if}
          {#if description?.catalog?.state === 'unavailable'}<div class="message error">{description.catalog.message || 'Version catalog is unavailable. Retry.'}<button type="button" disabled={frozen} onclick={refreshDescription}>Retry catalog</button></div>{:else if description?.catalog?.state === 'stale'}<p class="note">Showing the last available provider catalog. Exact selected versions are unchanged.</p>{/if}
        {/if}
      </div>
      <footer>
        <button type="button" class="secondary" disabled={frozen} onclick={() => transition('dismiss')}>Later</button>
        {#if prompt}<button type="button" class="primary" disabled={frozen} onclick={beginGuidedSetup}>Initialize Instance</button>
        {:else if !wizard}<button type="button" disabled={frozen} onclick={beginGuidedSetup}>{instance.configuration.exists ? 'Continue setup' : 'Set up another way'}</button>{#if !instance.configuration.exists}<button type="button" class="primary" disabled={frozen || importLoading || !instance.initialization.manifestValid} onclick={importDetectedManifest}>{importLoading ? 'Reading declaration…' : 'Import instance.toml'}</button>{/if}
        {:else if !identityLocked}
          {#if instance.initialization.manifestExists}<button type="button" disabled={frozen} onclick={() => transition('back-to-detected')}>Back to detected file</button>{/if}
          <button type="button" class="primary" disabled={frozen || loadingSaved || (instance.configuration.exists && !configuration?.revision) || !supported || !flow.descriptionCurrent || !description?.canSubmit || flow.pending.describe || Boolean(inputError)} onclick={createFromWizard}>{flow.status === 'submitting' ? 'Saving…' : configuration?.exists ? 'Save Instance' : 'Create Instance'}</button>
        {/if}
      </footer>
    </div>
  </dialog>
  {#if libraryOpen}<JavaRuntimeLibrary onClose={() => libraryOpen = false} onInventoryChanged={updateInventory} onInstalled={onRefresh} />{/if}
{/if}

<style>
  dialog { width: min(760px, calc(100vw - 28px)); max-height: calc(100vh - 32px); padding: 0; overflow: hidden; border: 1px solid var(--line-strong); border-radius: 16px; background: var(--surface); color: var(--text); box-shadow: 0 24px 90px #000c; }
  dialog::backdrop { background: #06080ddd; backdrop-filter: blur(6px); }
  .shell { display: grid; grid-template-rows: auto auto minmax(0, 1fr) auto; max-height: calc(100vh - 34px); }
  header { display: grid; grid-template-columns: auto 1fr auto; gap: 13px; padding: 20px 22px; border-bottom: 1px solid var(--line); }
  .mark { color: var(--accent); } header span { color: var(--accent); font-size: .66rem; font-weight: 800; letter-spacing: .13em; } h2 { margin: 3px 0; font-size: 1.15rem; }
  header p, .note, small { color: var(--muted); font-size: .77rem; line-height: 1.5; } .close { align-self: start; }
  .body { min-height: 0; padding: 16px 22px; overflow: auto; scrollbar-gutter: stable; }
  .message, .diagnostic { display: flex; gap: 9px; padding: 10px; border-radius: 8px; } .error, .diagnostic { color: var(--danger); background: #c9827014; }
  .detected-card { display: flex; gap: 12px; align-items: center; padding: 16px; border: 1px solid var(--line); border-radius: 11px; background: var(--surface-raised); } .detected-card div, .diagnostic { display: grid; gap: 4px; }
  fieldset { border: 0; margin: 0; padding: 0; display: grid; gap: 14px; } h3 { margin: 0 0 10px; font-size: .85rem; } label { display: grid; align-content: start; min-width: 0; gap: 4px; color: var(--muted); font-size: .75rem; font-weight: 700; }
  input, select { width: 100%; height: 38px; min-height: 38px; box-sizing: border-box; padding: 9px 10px; border: 1px solid var(--line); border-radius: 8px; background: var(--surface-soft); color: var(--text); font: inherit; }
  .fields { display: grid; align-items: start; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 9px; } .wide { grid-column: 1 / -1; } .field-error { color: var(--danger); }
  .runtime-field { display: grid; align-content: start; min-width: 0; gap: 4px; }
  .runtime-control { display: grid; grid-template-columns: minmax(0, 1fr) 38px; align-items: start; gap: 6px; }
  .runtime-control select { min-width: 0; } .manage-runtimes { width: 38px; height: 38px; padding: 0; }
  .field-error { display: grid; gap: 4px; } .field-error small { color: inherit; }
  .field-feedback { display: block; height: 34px; overflow: auto; overflow-wrap: anywhere; font-weight: 500; }
  .field-feedback small { display: block; }
  .field-feedback .field-hint { color: var(--muted); }
  input[aria-invalid="true"], select[aria-invalid="true"] { border-color: var(--danger); }
  .validation-slot { display: flow-root; }
  .validation-summary { display: flex; align-items: center; gap: 12px; box-sizing: border-box; height: 88px; padding: 10px 12px; margin: 12px 22px 0; border: 1px solid var(--accent); border-radius: 9px; background: var(--surface-raised); }
  .validation-summary.invalid { border-color: var(--danger); }
  .summary-copy { flex: 1; min-width: 0; max-height: 100%; overflow: auto; overflow-wrap: anywhere; display: grid; gap: 3px; }
  .summary-copy strong { font-size: .8rem; } .validation-summary.invalid strong { color: var(--danger); }
  .summary-copy small { font-size: .72rem; } .summary-action { flex: 0 0 92px; } .summary-action button { width: 100%; }
  .method-grid { display: grid; grid-auto-flow: column; grid-auto-columns: minmax(0, 1fr); gap: 7px; }
  .method-grid button { height: 38px; min-width: 0; padding: 6px; font-size: .75rem; }
  .method-help { height: 42px; overflow: auto; margin: 7px 0 0; color: var(--muted); font-size: .72rem; line-height: 1.5; }
  .method-grid button.active { border-color: var(--accent); background: #88a9c612; color: var(--accent); }
  button { display: inline-flex; align-items: center; justify-content: center; gap: 7px; padding: 8px 11px; border: 1px solid var(--line); border-radius: 8px; background: var(--surface-raised); color: var(--text); cursor: pointer; font-weight: 750; } button.primary { border-color: transparent; background: var(--accent); color: #18232d; } button:disabled { opacity: .4; cursor: not-allowed; }
  footer { display: flex; justify-content: flex-end; gap: 8px; padding: 15px 22px; border-top: 1px solid var(--line); } .secondary { margin-right: auto; }
  @media (max-width: 600px) { .fields { grid-template-columns: 1fr; } header { padding: 15px; gap: 9px; } .body { padding: 14px 15px; } .validation-summary { margin-inline: 15px; gap: 8px; } footer { flex-wrap: wrap; padding: 12px 15px; } }
</style>
