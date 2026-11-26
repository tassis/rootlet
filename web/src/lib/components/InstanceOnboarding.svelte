<script lang="ts">
  import { goto } from '$app/navigation';
  import { onDestroy, untrack } from 'svelte';
  import { AlertTriangle, Check, FileInput, RefreshCw, Rocket, X } from '@lucide/svelte';
  import { formatArguments, parseArguments } from '#lib/arguments.js';
  import { bootstrapInstance, describeOnboarding, getInstance, getInstanceConfiguration, getJavaInventory, getProviders, type BootstrapConfirmation, type JavaRuntimeDescriptor } from '#lib/api/rootlet.ts';
  import { createDraftSession, newOnboardingDraft, type LaunchMethod } from '#lib/onboarding-draft.js';
  import { onboardingEntryPhase, transitionOnboarding } from '#lib/onboarding-flow.js';
  import type { OnboardingDescription, OnboardingField, ProviderDescriptor } from '#lib/onboarding.ts';
  import type { Instance, Runtime } from '#lib/rootlet.ts';

  let { instance, runtime, loading, restart = false, onRefresh, onConfigurationSaved, onGuidedInitialized }: {
    instance: Instance; runtime: Runtime; loading: boolean; restart?: boolean;
    onRefresh: () => Promise<void>; onConfigurationSaved: () => void;
    onGuidedInitialized: (confirmation: BootstrapConfirmation) => void;
  } = $props();

  const session = createDraftSession(newOnboardingDraft({ kind: 'minecraft-java' }), (next) => { flow = next; });
  let flow = $state.raw(session.state);
  let phaseOverride = $state<'hidden' | 'prompt' | 'detected' | 'guided'>();
  let providers = $state.raw<ProviderDescriptor[]>([]);
  let providerError = $state('');
  let argumentErrors = $state<Record<string, string>>({});
  const inputError = $derived(Object.values(argumentErrors).filter(Boolean).join(' '));
  let started = false;
  let disposed = false;

  const entryPhase = $derived(onboardingEntryPhase({ restart, loading, runtimeStatus: runtime.status, initializationState: instance.initialization.state, manifestExists: instance.initialization.manifestExists, manifestInspectError: instance.initialization.manifestInspectError }));
  const frozen = $derived(flow.status !== 'editing');
  const phase = $derived(frozen && flow.status !== 'initialized' ? 'guided' : runtime.status === 'offline' ? phaseOverride ?? entryPhase : 'hidden');
  const wizard = $derived(phase === 'guided');
  const prompt = $derived(phase === 'prompt');
  const draft = $derived(flow.draft);
  const method = $derived<LaunchMethod>(draft.setup?.mode === 'managed' ? 'managed' : draft.process?.family === 'script' ? 'script' : draft.process?.family === 'exec' ? 'exec' : 'existing-jar');
  const usesJava = $derived(draft.process?.family === 'java');
  const description = $derived(flow.results.describe as OnboardingDescription | undefined);
  const inventory = $derived(flow.results.inventory as { runtimes: JavaRuntimeDescriptor[] } | undefined);
  const supported = $derived(providers.some((provider) => provider.kind === draft.kind) && ['minecraft-java', 'generic-java', 'generic-server'].includes(draft.kind));
  const gameFields = $derived(description?.groups.flatMap((group) => group.fields).filter((field) => ['config.platform', 'config.version', 'config.platformVersion'].includes(field.key)) ?? []);
  const java = $derived(draft.process?.family === 'java' ? draft.process.java : undefined);
  const argsKey = $derived(`process.${draft.process?.family ?? 'exec'}.args`);
  const validRuntimes = $derived(inventory?.runtimes.filter((candidate) => candidate.valid) ?? []);

  onDestroy(() => { disposed = true; session.dispose(); });

  function attachDialog(node: HTMLDialogElement) {
    node.showModal();
    if (!started) {
      started = true;
      void loadProviders();
      if (!instance.configuration.exists) refreshDraftData();
    }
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

  function transition(event: 'start-guided' | 'back-to-detected' | 'dismiss' | 'complete') {
    if (frozen && event !== 'complete') return;
    phaseOverride = transitionOnboarding(phase, event);
  }

  function refreshDescription() {
    const snapshot = structuredClone(draft);
    void session.query('describe', () => describeOnboarding(snapshot));
  }

  function refreshDraftData() {
    refreshDescription();
    if (usesJava) void session.query('inventory', getJavaInventory);
  }

  function resetDraft(kind: string, platform = '', nextMethod?: LaunchMethod) {
    if (frozen || instance.configuration.exists) return;
    const selectedMethod = nextMethod ?? (kind === 'minecraft-java' ? 'managed' : kind === 'generic-java' ? 'existing-jar' : 'exec');
    if (!session.reset(newOnboardingDraft({ kind, platform, method: selectedMethod }))) return;
    argumentErrors = {};
    // Navigation and all draft-derived results were discarded with the draft.
    phaseOverride = 'guided';
    refreshDraftData();
  }

  function fenceDraftEvents(node: HTMLFieldSetElement) {
    // A browser may deliver the old focused input's change event after the
    // platform select has already replaced the draft. Its handler must not
    // write that old text into the new model, even before Svelte removes it.
    const generation = untrack(() => session.state.generation);
    const guard = (event: Event) => {
      if (generation !== session.state.generation) event.stopImmediatePropagation();
    };
    node.addEventListener('change', guard, true);
    node.addEventListener('input', guard, true);
    return () => {
      node.removeEventListener('change', guard, true);
      node.removeEventListener('input', guard, true);
    };
  }

  const editable = new Set(['name', 'runtimeId', 'config.version', 'config.platformVersion', 'process.java.initialHeap', 'process.java.maximumHeap', 'process.java.minimumVersion', 'process.java.jar', 'process.java.jvmArgs', 'process.java.args', 'process.script.unix', 'process.script.windows', 'process.script.args', 'process.exec.command', 'process.exec.args', 'process.stop', 'process.stop.command', 'process.stop.timeoutSeconds']);
  function changeField(key: string, value: unknown) {
    if (frozen || !editable.has(key)) return;
    const next = structuredClone(draft);
    let target = next as unknown as Record<string, unknown>;
    const parts = key.split('.');
    for (const part of parts.slice(0, -1)) {
      const child = target[part];
      if (!child || typeof child !== 'object') return;
      target = child as Record<string, unknown>;
    }
    target[parts.at(-1)!] = value;
    session.edit(next, key);
    argumentErrors[key] = '';
    refreshDescription();
  }

  function valueAt(key: string): unknown {
    return key.split('.').reduce<unknown>((value, part) => value && typeof value === 'object' ? (value as Record<string, unknown>)[part] : undefined, draft);
  }

  function changeArguments(key: string, text: string) {
    try { changeField(key, parseArguments(text)); }
    catch (cause) { argumentErrors[key] = cause instanceof Error ? cause.message : 'Invalid arguments.'; }
  }

  function changeGameField(field: OnboardingField, value: string) {
    if (field.key === 'config.platform') resetDraft(draft.kind, value);
    else changeField(field.key, value || null);
  }

  function changeStop(method: string) {
    changeField('process.stop', method === 'stdin' ? { method, command: '', timeoutSeconds: 30 } : method === 'terminate' ? { method, command: null, timeoutSeconds: 30 } : { method, command: null, timeoutSeconds: null });
  }

  async function readAuthority(): Promise<BootstrapConfirmation | null> {
    const configuration = await getInstanceConfiguration();
    if (configuration.state === 'absent' && !configuration.exists) return null;
    if (configuration.state !== 'valid' || !configuration.exists) throw new Error('Local authority needs attention.');
    // A failed readiness refresh cannot undo confirmed local authority.
    const refreshed = await getInstance().catch(() => undefined);
    return { configuration, readiness: refreshed?.readiness ?? null };
  }

  async function finish(confirmation: BootstrapConfirmation | undefined) {
    if (!confirmation) return;
    transition('complete');
    onConfigurationSaved();
    onGuidedInitialized(confirmation);
    await onRefresh();
  }

  async function createFromWizard() {
    if (!supported || !description?.canSubmit || flow.pending.describe || inputError || frozen) return;
    const snapshot = structuredClone(draft);
    await finish(await session.submit(() => bootstrapInstance({ source: 'guided', draft: snapshot }), readAuthority));
  }

  async function importDetectedManifest() {
    if (frozen || instance.configuration.exists) return;
    await finish(await session.submit(() => bootstrapInstance({ source: 'root' }), readAuthority));
  }

  function beginGuidedSetup() {
    transition('start-guided');
    if (!instance.configuration.exists) refreshDraftData();
  }
</script>

{#if phase !== 'hidden'}
  <dialog {@attach attachDialog} aria-labelledby="onboarding-title" oncancel={(event) => { event.preventDefault(); transition('dismiss'); }}>
    <div class="shell">
      <header>
        <div class="mark"><Rocket size={21} /></div>
        <div><span>INSTANCE READINESS</span><h2 id="onboarding-title">{prompt ? 'Initialize this Instance?' : wizard ? 'Set up this Instance' : 'Existing Instance detected'}</h2><p>{prompt ? 'Rootlet needs an Instance definition before it can prepare or launch a server.' : 'Initialization never installs or starts the server. You control preparation and Start.'}</p></div>
        <button type="button" class="close" disabled={frozen} aria-label="Continue to console without setup" onclick={() => transition('dismiss')}><X size={17} /></button>
      </header>
      <div class="body">
        {#if flow.error || inputError || providerError}<div class="message error" role="alert"><AlertTriangle size={16} /><span>{flow.error || inputError || providerError}</span></div>{/if}
        {#if flow.status === 'uncertain'}<div class="message" role="status">The request may already have initialized this Instance. Switching and resubmission are frozen.<button type="button" disabled={flow.checkingAuthority} onclick={async () => finish(await session.checkAuthority(readAuthority))}>Check instance state</button></div>{/if}
        {#if prompt}
          <div class="detected-card"><Rocket size={24} /><div><strong>Set up a game server in this managed root</strong><span>You can review the Console first and return when ready.</span></div></div>
        {:else if !wizard}
          <div class="detected-card"><FileInput size={23} /><div><strong>instance.toml</strong><span>{instance.initialization.manifestInspectError || (instance.initialization.manifestValid ? 'Declaration detected and ready to review.' : 'The declaration needs attention before import.')}</span></div>{#if instance.initialization.manifestValid}<Check size={18} />{/if}</div>
          {#each instance.initialization.manifestDiagnostics as diagnostic, index (`${diagnostic.path}:${index}`)}<div class="diagnostic"><strong>{diagnostic.path}</strong><span>{diagnostic.message}</span></div>{/each}
          <p class="note">{instance.configuration.exists ? 'The local Instance remains authoritative. Its identity is fixed; repair or remove files manually if necessary.' : 'Importing creates .rootlet/instance.json. The TOML remains an optional declaration source.'}</p>
        {:else if instance.configuration.exists}
          <div class="message">This Instance is initialized. Identity and platform are fixed. Name, memory, arguments and runtime settings remain editable in Instance settings.</div>
          <button type="button" onclick={() => { transition('dismiss'); void goto('/instance?action=configuration&section=launch'); }}>Edit Instance settings</button>
        {:else}
          {#key flow.generation}
          <fieldset disabled={frozen} {@attach fenceDraftEvents}>
            <section><h3>1 · Workload</h3><label>Type<select value={draft.kind} onchange={(event) => resetDraft(event.currentTarget.value)}>{#if !providers.some((provider) => provider.kind === draft.kind)}<option value={draft.kind}>{draft.kind}</option>{/if}{#each providers as provider (provider.kind)}<option value={provider.kind}>{provider.label}</option>{/each}</select></label>
              {#if !supported}<p class="field-error">{providerError || 'Load a supported provider before initializing.'}</p>{/if}
            </section>
            <section><h3>2 · Launch method</h3><label>Method<select value={method} onchange={(event) => resetDraft(draft.kind, '', event.currentTarget.value as LaunchMethod)}>{#if draft.kind === 'minecraft-java'}<option value="managed">Managed server</option>{/if}<option value="existing-jar">Existing server JAR</option>{#if draft.kind === 'generic-server'}<option value="script">Script</option><option value="exec">Executable</option>{/if}</select></label></section>
            <section><h3>3 · Launch details</h3><div class="fields">
              <label>Name<input value={draft.name ?? ''} onchange={(event) => changeField('name', event.currentTarget.value || null)} /></label>
              {#each gameFields as field (field.key)}
                <label>{field.label}
                  {#if field.type === 'select'}
                    <select value={String(valueAt(field.key) ?? '')} disabled={field.optionsStatus === 'unavailable' || field.optionsStatus === 'needs-input'} onchange={(event) => changeGameField(field, event.currentTarget.value)}><option value="">Choose {field.label.toLowerCase()}</option>{#if valueAt(field.key) && !field.options?.some((option) => option.value === valueAt(field.key))}<option value={String(valueAt(field.key))}>{String(valueAt(field.key))} · selected</option>{/if}{#each field.options ?? [] as option (String(option.value))}<option value={String(option.value)}>{option.label}</option>{/each}</select>
                  {:else}<input value={String(valueAt(field.key) ?? '')} onchange={(event) => changeGameField(field, event.currentTarget.value)} />{/if}
                  {#if field.optionsStatus === 'needs-input'}<small>First provide {field.needs?.join(', ')}.</small>{/if}
                </label>
              {/each}
              {#if java}
                <label>Initial RAM<input value={java.initialHeap ?? ''} placeholder="Optional, e.g. 1G" onchange={(event) => changeField('process.java.initialHeap', event.currentTarget.value || null)} /></label>
                <label>Maximum RAM<input value={java.maximumHeap ?? ''} placeholder="Optional, e.g. 4G" onchange={(event) => changeField('process.java.maximumHeap', event.currentTarget.value || null)} /></label>
                {#if method === 'existing-jar'}<label>JAR path<input value={java.jar ?? ''} onchange={(event) => changeField('process.java.jar', event.currentTarget.value)} /></label><label>Required Java major<input type="number" min="1" value={java.minimumVersion ?? ''} onchange={(event) => changeField('process.java.minimumVersion', event.currentTarget.value ? Number(event.currentTarget.value) : null)} /></label>{/if}
                <label class="wide">JVM arguments<input value={formatArguments(java.jvmArgs)} onchange={(event) => changeArguments('process.java.jvmArgs', event.currentTarget.value)} /></label>
              {:else if draft.process?.family === 'script'}
                <label>Unix script<input value={draft.process.script.unix ?? ''} onchange={(event) => changeField('process.script.unix', event.currentTarget.value || null)} /></label><label>Windows script<input value={draft.process.script.windows ?? ''} onchange={(event) => changeField('process.script.windows', event.currentTarget.value || null)} /></label>
              {:else if draft.process?.family === 'exec'}<label class="wide">Executable command or relative path<input value={draft.process.exec.command} onchange={(event) => changeField('process.exec.command', event.currentTarget.value)} /></label>{/if}
              <label class="wide">Server arguments<input value={formatArguments((valueAt(argsKey) as string[]) ?? [])} onchange={(event) => changeArguments(argsKey, event.currentTarget.value)} /><small>Quote values containing spaces. No shell expansion is performed.</small></label>
              {#if description?.groups.some((group) => group.fields.some((field) => field.key === argsKey && Array.isArray(field.suggestedValue)))}<button type="button" onclick={() => { const field = description?.groups.flatMap((group) => group.fields).find((field) => field.key === argsKey); if (field) changeField(argsKey, field.suggestedValue); }}>Use provider-suggested arguments</button>{/if}
              {#if draft.process?.stop}
                <label>Stop method<select value={draft.process.stop.method} onchange={(event) => changeStop(event.currentTarget.value)}><option value="stdin">stdin command</option><option value="terminate">Terminate</option><option value="kill">Kill immediately</option></select></label>
                {#if draft.process.stop.method === 'stdin'}<label>Stop command<input value={draft.process.stop.command} onchange={(event) => changeField('process.stop.command', event.currentTarget.value)} /></label>{/if}
                {#if draft.process.stop.method !== 'kill'}<label>Stop timeout seconds<input type="number" min="1" value={draft.process.stop.timeoutSeconds} onchange={(event) => changeField('process.stop.timeoutSeconds', Number(event.currentTarget.value))} /></label>{/if}
              {/if}
            </div></section>
            {#if usesJava}<section><h3>4 · Java runtime</h3><label>Runtime<select value={draft.runtimeId ?? 'auto'} onchange={(event) => changeField('runtimeId', event.currentTarget.value)}><option value="auto">Match the required Java version</option>{#each validRuntimes as candidate (candidate.id)}<option value={candidate.id}>{candidate.displayName} · Java {candidate.major ?? '?'}</option>{/each}</select></label><button type="button" disabled={flow.pending.inventory} onclick={() => session.query('inventory', getJavaInventory)}><RefreshCw size={14} /> Scan again</button>{#if flow.errors.inventory}<p class="field-error">{flow.errors.inventory}</p>{/if}</section>{/if}
          </fieldset>
          {/key}
          {#if flow.pending.describe}<p class="note" aria-live="polite">Checking parameters and provider options…</p>{/if}
          {#if flow.errors.describe}<div class="message error" role="alert">{flow.errors.describe}</div>{/if}
          {#if description?.catalog?.state === 'unavailable'}<div class="message error">{description.catalog.message || 'Version catalog is unavailable. Retry.'}<button type="button" disabled={frozen} onclick={refreshDescription}>Retry catalog</button></div>{:else if description?.catalog?.state === 'stale'}<p class="note">Showing the last available provider catalog. Exact selected versions are unchanged.</p>{/if}
          {#each description?.diagnostics ?? [] as diagnostic, index (`${diagnostic.path}:${index}`)}<div class="diagnostic"><strong>{diagnostic.path}</strong><span>{diagnostic.message}</span></div>{/each}
          {#if description?.missingParameters.length}<p class="note">Still needed: {description.missingParameters.join(', ')}</p>{/if}
        {/if}
      </div>
      <footer>
        <button type="button" class="secondary" disabled={frozen} onclick={() => transition('dismiss')}>Later</button>
        {#if prompt}<button type="button" class="primary" disabled={frozen} onclick={beginGuidedSetup}>Initialize Instance</button>
        {:else if !wizard}<button type="button" disabled={frozen} onclick={beginGuidedSetup}>{instance.configuration.exists ? 'Continue setup' : 'Set up another way'}</button>{#if !instance.configuration.exists}<button type="button" class="primary" disabled={frozen || !instance.initialization.manifestValid} onclick={importDetectedManifest}>Import instance.toml</button>{/if}
        {:else if !instance.configuration.exists}
          {#if instance.initialization.manifestExists}<button type="button" disabled={frozen} onclick={() => transition('back-to-detected')}>Back to detected file</button>{/if}
          <button type="button" class="primary" disabled={frozen || !supported || !description?.canSubmit || flow.pending.describe || Boolean(inputError)} onclick={createFromWizard}>{flow.status === 'submitting' ? 'Creating…' : 'Create Instance'}</button>
        {/if}
      </footer>
    </div>
  </dialog>
{/if}

<style>
  dialog { width: min(760px, calc(100vw - 28px)); max-height: calc(100vh - 32px); padding: 0; overflow: hidden; border: 1px solid var(--line-strong); border-radius: 16px; background: var(--surface); color: var(--text); box-shadow: 0 24px 90px #000c; }
  dialog::backdrop { background: #06080ddd; backdrop-filter: blur(6px); }
  .shell { display: grid; grid-template-rows: auto minmax(0, 1fr) auto; max-height: calc(100vh - 34px); }
  header { display: grid; grid-template-columns: auto 1fr auto; gap: 13px; padding: 20px 22px; border-bottom: 1px solid var(--line); }
  .mark { color: var(--accent); } header span { color: var(--accent); font-size: .66rem; font-weight: 800; letter-spacing: .13em; } h2 { margin: 3px 0; font-size: 1.15rem; }
  header p, .note, small { color: var(--muted); font-size: .77rem; line-height: 1.5; } .close { align-self: start; }
  .body { min-height: 280px; padding: 20px 22px; overflow: auto; }
  .message, .diagnostic { display: flex; gap: 9px; padding: 10px; border-radius: 8px; } .error, .diagnostic { color: var(--danger); background: #c9827014; }
  .detected-card { display: flex; gap: 12px; align-items: center; padding: 16px; border: 1px solid var(--line); border-radius: 11px; background: var(--surface-raised); } .detected-card div, .diagnostic { display: grid; gap: 4px; }
  fieldset { border: 0; margin: 0; padding: 0; display: grid; gap: 18px; } h3 { font-size: .85rem; } label { display: grid; gap: 6px; color: var(--muted); font-size: .75rem; font-weight: 700; }
  input, select { width: 100%; box-sizing: border-box; padding: 9px 10px; border: 1px solid var(--line); border-radius: 8px; background: var(--surface-soft); color: var(--text); font: inherit; }
  .fields { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 9px; } .wide { grid-column: 1 / -1; } .field-error { color: var(--danger); }
  button { display: inline-flex; align-items: center; justify-content: center; gap: 7px; padding: 8px 11px; border: 1px solid var(--line); border-radius: 8px; background: var(--surface-raised); color: var(--text); cursor: pointer; font-weight: 750; } button.primary { border-color: transparent; background: var(--accent); color: #18232d; } button:disabled { opacity: .4; cursor: not-allowed; }
  footer { display: flex; justify-content: flex-end; gap: 8px; padding: 15px 22px; border-top: 1px solid var(--line); } .secondary { margin-right: auto; }
  @media (max-width: 600px) { .fields { grid-template-columns: 1fr; } footer { flex-wrap: wrap; } }
</style>
