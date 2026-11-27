<script lang="ts">
  import { get } from 'svelte/store';
  import { onMount, setContext } from 'svelte';
  import { beforeNavigate, goto } from '$app/navigation';
  import { page } from '$app/state';
  import '#app.css';
  import {
    Activity,
    AlertTriangle,
    Archive,
    Box,
    Check,
    CircleDashed,
    CircleGauge,
    Command,
    FolderCog,
    Globe2,
    KeyRound,
    ListRestart,
    Play,
    Power,
    RefreshCw,
    Settings,
    SlidersHorizontal,
    Square,
    TerminalSquare,
    UsersRound,
    WandSparkles
  } from '@lucide/svelte';
  import QuickSetupDialog from '#components/QuickSetupDialog.svelte';
  import InstanceOnboarding from '#components/InstanceOnboarding.svelte';
  import PreparationPreviewDialog from '#components/PreparationPreviewDialog.svelte';
  import { preserveManifestInspection } from '#lib/instance-refresh.js';
  import { createLiveUpdates, type LiveReadScope, type LiveStatus } from '#lib/live-updates.js';
  import { ObsoleteReadError, isObsoleteReadError } from '#lib/api/client.ts';
  import {
    getInstance,
    getRuntime,
    getPreparation,
    getServerLogs,
    getServerLogSnapshot,
    liveEventsURL,
    prepareInstance as requestInstancePreparation,
    runServerAction,
    sendServerCommand,
    type BootstrapConfirmation,
    type InstanceImportPreview
  } from '#lib/api/rootlet.ts';
  import {
    createServerStores,
    serverContextKey,
    type Instance,
    type QuickSetupAction,
    type Runtime,
    type ServerContext,
    type SetupAction
  } from '#lib/rootlet.ts';

  let { children } = $props();

  const maxClientLogLines = 10_001;
  const logResyncMessage = '[Rootlet] Console history resynchronized; showing the latest retained output.';

  const rootletNav = [
    { id: 'settings', href: '/settings', label: 'Settings', caption: 'Rootlet options', icon: Settings },
    { id: 'instance', href: '/instance', label: 'Instance', caption: 'Launch contract', icon: CircleGauge },
    { id: 'console', href: '/console', label: 'Console', caption: 'Live output', icon: TerminalSquare }
  ];
  const driverNavOptions = [
    { id: 'configuration', href: '/configuration', label: 'Configuration', caption: 'Server properties', icon: SlidersHorizontal, capability: 'configuration' },
    { id: 'players', href: '/players', label: 'Players', caption: 'Access and roles', icon: UsersRound, capability: 'players' },
    { id: 'access', href: '/access', label: 'Access', caption: 'Lists and operators', icon: KeyRound, capability: 'access' },
    { id: 'worlds', href: '/worlds', label: 'Worlds', caption: 'Rules and saves', icon: Globe2, capability: 'worlds' },
    { id: 'backups', href: '/backups', label: 'Backups', caption: 'World archives', icon: Archive, capability: 'backups' }
  ];
  const { instance, runtime, preparation, logs, loading, actionPending, settingsDirty, configurationVersion } = createServerStores();
  let error = $state('');
  let readErrors = $state({ instance: '', runtime: '', logs: '', preparation: '' });
  const displayedError = $derived(error || readErrors.instance || readErrors.runtime || readErrors.logs || readErrors.preparation);
  let transportStatus = $state<LiveStatus>('connecting');
  let refreshing = $state(false);
  let disposed = false;
  let setupAction = $state<QuickSetupAction>();
  let setupOpen = $state(false);
  let preparationOpen = $state(false);
  // Rekey identifies an explicit open request. restart remains entry context,
  // not a one-shot event to consume after the dialog first opens.
  let onboardingRequestId = $state(0);
  let onboardingImportSeed = $state.raw<InstanceImportPreview>();
  let logCursor = 0;
  let logGeneration = 0;
  let suppressNextLogReset = false;
  let logSnapshotNeeded = true;
  let runtimeRefreshQueued = false;
  let runtimeRefreshPromise: Promise<void> | undefined;
  let preparationRefreshQueued = false;
  let preparationRefreshPromise: Promise<void> | undefined;
  let preparationReadEpoch = 0;
  let lastPreparationAttempt = 0;
  let minimumPreparationAttempt = 0;
  let instanceRefreshQueued = false;
  let instanceManifestInspectionQueued = false;
  let instanceRefreshPromise: Promise<void> | undefined;
  let authorityEpoch = 0;
  let pendingInitializationGuidance = false;
  let logsRefreshQueued = false;
  let logsRefreshPromise: Promise<void> | undefined;
  let discardDirtyOnNextNavigation = false;

  const live = createLiveUpdates({
    url: liveEventsURL,
    refresh: {
      instance: async (scope) => { requireCurrent(scope); await refreshInstance(false, true); requireCurrent(scope); },
      runtime: async (scope) => { requireCurrent(scope); await refreshRuntime(true); requireCurrent(scope); },
      preparation: async (scope) => { requireCurrent(scope); await refreshPreparation(true); requireCurrent(scope); },
      logs: async (scope) => { requireCurrent(scope); await refreshLogs(true); requireCurrent(scope); }
    },
    isObsoleteError: isObsoleteReadError,
    onStatus: (status) => { transportStatus = status; },
    onEpochChange: (previous) => {
      authorityEpoch++;
      preparationReadEpoch++;
      lastPreparationAttempt = 0;
      minimumPreparationAttempt = 0;
      preparation.set(null);
      logGeneration++;
      logCursor = 0;
      logSnapshotNeeded = true;
      suppressNextLogReset = previous === null;
      if (previous !== null) logs.set([]);
    }
  });

  function requireCurrent(scope: LiveReadScope) {
    if (disposed || !scope.isCurrent()) throw new ObsoleteReadError();
  }

  function retryObsolete(cause: unknown, scope: LiveReadScope) {
    return !disposed && (!scope.isCurrent() || isObsoleteReadError(cause)) && document.visibilityState === 'visible';
  }

  let active = $derived(page.url.pathname.split('/')[1] || 'instance');
  let driverNav = $derived(driverNavOptions.filter((item) => $instance.driver.capabilities.includes(item.capability)));
  let activeItem = $derived([...rootletNav, ...driverNav].find((item) => item.id === active) ?? rootletNav[0]);
  let isOnline = $derived($runtime.status === 'online');
  let isRunning = $derived($runtime.status !== 'offline');
  let ownsProcess = $derived(($runtime.pid ?? 0) > 0);
  let isBusy = $derived($runtime.status === 'preparing' || $runtime.status === 'starting' || $runtime.status === 'stopping');
  let preparationBlocker = $derived($instance.preparationPlan.find((step) => step.decision === 'blocked'));
  let canAutoPrepare = $derived(!preparationBlocker && $instance.readiness.some((check) => check.action === 'prepare' && check.state !== 'ready'));
  let startBlocker = $derived($instance.readiness.find((check) =>
    !check.optional && ['configuration', 'eula', 'launch'].includes(check.id) && ['blocked', 'missing', 'unknown'].includes(check.state)
      && !(check.id === 'launch' && canAutoPrepare)
  ));
  let canStart = $derived($runtime.status === 'offline' && $instance.configuration.state === 'valid' && ($instance.configured || canAutoPrepare) && !startBlocker && !preparationBlocker);
  let startDisabledReason = $derived.by(() => {
    if ($actionPending) return 'Another Instance action is in progress.';
    if ($runtime.status !== 'offline') return `The Instance is currently ${$runtime.status}.`;
    if (preparationBlocker) return preparationBlocker.detail;
    if (startBlocker) return startBlocker.detail || `${startBlocker.label} must be resolved before launch.`;
    if ((!$instance.configured && !canAutoPrepare) || $instance.configuration.state !== 'valid') return 'Complete the required Instance configuration before launch.';
    if (canAutoPrepare) return 'Prepare the incomplete Instance, then start it.';
    return 'Start the Instance. Optional features such as RCON can be configured later.';
  });
  let canStop = $derived(ownsProcess && isRunning);
  let showsPlayerMonitor = $derived(($runtime.pid ?? 0) > 0 || isOnline);
  let contractChecks = $derived($instance.readiness.filter((check) => !check.optional && check.state !== 'inactive'));
  let readyChecks = $derived(contractChecks.filter((check) => check.state === 'ready').length);
  let totalChecks = $derived(contractChecks.length);
  let contractReady = $derived(totalChecks > 0 && readyChecks === totalChecks);
  let eulaAccepted = $derived($instance.readiness.some((check) => check.id === 'eula' && check.state === 'ready'));

  function refreshInstance(inspectManifest = false, strict = false): Promise<void> {
    if (disposed) return strict ? Promise.reject(new ObsoleteReadError()) : Promise.resolve();
    instanceRefreshQueued = true;
    instanceManifestInspectionQueued ||= inspectManifest;
    if (!instanceRefreshPromise) {
      instanceRefreshPromise = (async () => {
        while (instanceRefreshQueued) {
          instanceRefreshQueued = false;
          const inspectQueuedManifest = instanceManifestInspectionQueued;
          const epoch = authorityEpoch;
          const scope = live.captureRead();
          instanceManifestInspectionQueued = false;
          try {
            const refreshed = await getInstance(inspectQueuedManifest, {
              signal: scope.signal,
              metadataObserver: (response) => !disposed && epoch === authorityEpoch && scope.metadataObserver(response)
            });
            requireCurrent(scope);
            if (epoch !== authorityEpoch) throw new ObsoleteReadError();
            const current = get(instance);
            instance.set(preserveManifestInspection(current, refreshed, inspectQueuedManifest));
            if (pendingInitializationGuidance && refreshed.configuration.state === 'valid') continueInitializationGuidance();
            readErrors.instance = '';
            loading.set(false);
          } catch (cause) {
            if (isObsoleteReadError(cause) || !scope.isCurrent() || epoch !== authorityEpoch) {
              instanceManifestInspectionQueued ||= inspectQueuedManifest;
              if (retryObsolete(cause, scope) || (!disposed && epoch !== authorityEpoch && document.visibilityState === 'visible')) { instanceRefreshQueued = true; continue; }
              throw new ObsoleteReadError();
            }
            requireCurrent(scope);
            readErrors.instance = cause instanceof Error ? cause.message : 'Unable to reach Rootlet';
            loading.set(false);
            if (instanceRefreshQueued) continue;
            throw cause;
          }
        }
      })().finally(() => {
        instanceRefreshPromise = undefined;
        if (instanceRefreshQueued && !disposed && document.visibilityState === 'visible') void refreshInstance();
      });
    }
    return strict ? instanceRefreshPromise : instanceRefreshPromise.catch(() => {});
  }

  function refreshRuntime(strict = false): Promise<void> {
    if (disposed) return strict ? Promise.reject(new ObsoleteReadError()) : Promise.resolve();
    runtimeRefreshQueued = true;
    if (!runtimeRefreshPromise) {
      runtimeRefreshPromise = (async () => {
        while (runtimeRefreshQueued) {
          runtimeRefreshQueued = false;
          const scope = live.captureRead();
          try {
            const refreshed = await getRuntime(scope);
            requireCurrent(scope);
            runtime.set(refreshed);
            readErrors.runtime = '';
          } catch (cause) {
            if (retryObsolete(cause, scope)) { runtimeRefreshQueued = true; continue; }
            requireCurrent(scope);
            if (isObsoleteReadError(cause)) throw cause;
            readErrors.runtime = cause instanceof Error ? cause.message : 'Unable to reach Rootlet';
            if (runtimeRefreshQueued) continue;
            throw cause;
          }
        }
      })().finally(() => {
        runtimeRefreshPromise = undefined;
        if (runtimeRefreshQueued && !disposed && document.visibilityState === 'visible') void refreshRuntime();
      });
    }
    return strict ? runtimeRefreshPromise : runtimeRefreshPromise.catch(() => {});
  }

  function refreshLogs(strict = false): Promise<void> {
    if (disposed) return strict ? Promise.reject(new ObsoleteReadError()) : Promise.resolve();
    logsRefreshQueued = true;
    if (!logsRefreshPromise) {
      logsRefreshPromise = (async () => {
        while (logsRefreshQueued && !disposed) {
          logsRefreshQueued = false;
          const generation = logGeneration;
          const scope = live.captureRead();
          try {
            let snapshot = logSnapshotNeeded;
            let batch = snapshot ? await getServerLogSnapshot(scope) : await getServerLogs(logCursor, scope);
            requireCurrent(scope);
            if (generation !== logGeneration) throw new ObsoleteReadError();
            if (!snapshot && (batch.reset || batch.hasMore)) {
              logSnapshotNeeded = true;
              snapshot = true;
              batch = await getServerLogSnapshot(scope);
              requireCurrent(scope);
              if (generation !== logGeneration) throw new ObsoleteReadError();
            }
            logCursor = batch.cursor;
            if (snapshot) {
              logs.set([...(suppressNextLogReset ? [] : [logResyncMessage]), ...batch.lines].slice(-maxClientLogLines));
              logSnapshotNeeded = false;
              suppressNextLogReset = false;
            } else if (batch.lines.length > 0) {
              logs.update((current) => [...current, ...batch.lines].slice(-maxClientLogLines));
            }
            readErrors.logs = '';
          } catch (cause) {
            if (retryObsolete(cause, scope) || (!disposed && generation !== logGeneration && document.visibilityState === 'visible')) { logsRefreshQueued = true; continue; }
            requireCurrent(scope);
            if (isObsoleteReadError(cause)) throw cause;
            readErrors.logs = cause instanceof Error ? cause.message : 'Unable to load server logs';
            if (logsRefreshQueued) continue;
            throw cause;
          }
        }
      })().finally(() => {
        logsRefreshPromise = undefined;
        if (logsRefreshQueued && !disposed && document.visibilityState === 'visible') void refreshLogs();
      });
    }
    return strict ? logsRefreshPromise : logsRefreshPromise.catch(() => {});
  }

  function refreshPreparation(strict = false): Promise<void> {
    if (disposed) return strict ? Promise.reject(new ObsoleteReadError()) : Promise.resolve();
    preparationRefreshQueued = true;
    if (!preparationRefreshPromise) {
      preparationRefreshPromise = (async () => {
        while (preparationRefreshQueued) {
          preparationRefreshQueued = false;
          const scope = live.captureRead();
          const epoch = preparationReadEpoch;
          try {
            const refreshed = await getPreparation({
              signal: scope.signal,
              metadataObserver: (response) => epoch === preparationReadEpoch && scope.metadataObserver(response)
            });
            requireCurrent(scope);
            if (epoch !== preparationReadEpoch) throw new ObsoleteReadError();
            const progress = refreshed.preparation;
            if (progress) lastPreparationAttempt = Math.max(lastPreparationAttempt, progress.attempt);
            preparation.set(progress && progress.attempt < minimumPreparationAttempt ? null : progress);
            readErrors.preparation = '';
          } catch (cause) {
            if (retryObsolete(cause, scope) || (!disposed && epoch !== preparationReadEpoch && document.visibilityState === 'visible')) { preparationRefreshQueued = true; continue; }
            requireCurrent(scope);
            if (isObsoleteReadError(cause)) throw cause;
            readErrors.preparation = cause instanceof Error ? cause.message : 'Unable to load preparation progress';
            if (preparationRefreshQueued) continue;
            throw cause;
          }
        }
      })().finally(() => {
        preparationRefreshPromise = undefined;
        if (preparationRefreshQueued && !disposed && document.visibilityState === 'visible') void refreshPreparation();
      });
    }
    return strict ? preparationRefreshPromise : preparationRefreshPromise.catch(() => {});
  }

  function invalidatePreparationRead(newAttempt = false) {
    preparationReadEpoch++;
    preparation.set(null);
    if (newAttempt) minimumPreparationAttempt = lastPreparationAttempt + 1;
  }

  async function refreshAll() {
    if (disposed) return;
    refreshing = true;
    try { await Promise.all([refreshInstance(), refreshRuntime(), refreshPreparation(), refreshLogs()]); }
    finally { if (!disposed) refreshing = false; }
  }

  function openQuickSetup(action: SetupAction) {
    if (action === 'initialize') {
      initializeInstance();
      return;
    }
    if (action === 'import' || action === 'configuration' || action === 'export') {
      void goto(`/instance?action=${action}`);
      return;
    }
    if (action === 'prepare') {
      if (isRunning || get(actionPending)) return;
      preparationOpen = true;
      return;
    }
    if (isRunning) return;
    if (action === 'eula') {
      void openEulaSetup();
      return;
    }
    setupAction = action;
    setupOpen = true;
  }

  async function openEulaSetup() {
    await refreshInstance();
    setupAction = 'eula';
    setupOpen = true;
  }

  async function initializeInstance() {
    await refreshInstance(true);
    onboardingImportSeed = undefined;
    onboardingRequestId += 1;
  }

  async function reviewInstanceImport(preview: InstanceImportPreview) {
    await refreshInstance(true);
    onboardingImportSeed = preview;
    onboardingRequestId += 1;
  }

  function confirmInitialization(confirmation: BootstrapConfirmation) {
    authorityEpoch += 1;
    const configuration = confirmation.configuration;
    instance.update((current) => ({
      ...current,
      name: configuration.definition?.name ?? current.name,
      configuration: { identityLocked: configuration.identityLocked, state: configuration.state, exists: configuration.exists, revision: configuration.revision, path: configuration.configurationPath, diagnostics: configuration.diagnostics },
      driver: { ...current.driver, id: configuration.definition?.kind },
      initialization: { ...current.initialization, state: 'ready' },
      readiness: confirmation.readiness ?? current.readiness
    }));
  }

  function promptForEula(confirmation: BootstrapConfirmation) {
    confirmInitialization(confirmation);
    pendingInitializationGuidance = true;
    if (confirmation.readiness !== null) continueInitializationGuidance();
    else void refreshInstance();
  }

  function continueInitializationGuidance() {
    pendingInitializationGuidance = false;
    const current = get(instance);
    const eula = current.readiness.find((check) => check.id === 'eula');
    if (eula && eula.state !== 'ready') {
      void openEulaSetup();
      return;
    }
    if (current.driver.id === 'minecraft-java') {
      setupAction = 'rcon';
      setupOpen = true;
      return;
    }
    guideToPreparation();
  }

  async function refreshLiveState() {
    await Promise.all([refreshRuntime(), refreshPreparation(), refreshLogs()]);
  }

  async function serverAction(action: 'start' | 'stop', reserved = false) {
    if (!reserved && get(actionPending)) return false;
    if (!reserved) actionPending.set(true);
    if (action === 'start') {
      invalidatePreparationRead(true);
      logGeneration++;
      logCursor = 0;
      logSnapshotNeeded = true;
      suppressNextLogReset = true;
      logs.set([]);
    }
    try {
      await runServerAction(action);
      if (action === 'start') invalidatePreparationRead();
      await Promise.all([refreshLiveState(), refreshInstance()]);
      return true;
    } catch (cause) {
      if (action === 'start') invalidatePreparationRead();
      error = cause instanceof Error ? cause.message : 'Server action failed';
      await Promise.all([refreshRuntime(), refreshPreparation(), refreshInstance()]);
      return false;
    } finally {
      actionPending.set(false);
    }
  }

  async function prepareInstance() {
    actionPending.set(true);
    invalidatePreparationRead(true);
    try {
      const operation = requestInstancePreparation();
      void refreshRuntime();
      void refreshPreparation();
      await operation;
      invalidatePreparationRead();
      await Promise.all([refreshRuntime(), refreshPreparation(), refreshInstance()]);
      return true;
    } catch (cause) {
      invalidatePreparationRead();
      error = cause instanceof Error ? cause.message : 'Instance preparation failed';
      await Promise.all([refreshRuntime(), refreshPreparation(), refreshInstance()]);
      return false;
    } finally {
      actionPending.set(false);
    }
  }

  async function quickSetupSaved(action: QuickSetupAction): Promise<QuickSetupAction | undefined> {
    await refreshInstance();
    if (action === 'eula') {
      setupAction = 'rcon';
      return setupAction;
    }
    guideToPreparation();
    return undefined;
  }

  async function quickSetupSkipped(action: QuickSetupAction) {
    setupOpen = false;
    if (action !== 'rcon') return;
    await refreshInstance();
    guideToPreparation();
  }

  function guideToPreparation() {
    setupOpen = false;
    const preparation = $instance.readiness.find((check) => check.action === 'prepare' && check.state !== 'ready');
    if ($runtime.status === 'offline' && preparation) {
      preparationOpen = true;
    }
  }

  async function handlePowerAction() {
    if (isRunning) {
      if (!canStop) return;
      await serverAction('stop');
      return;
    }
    const discardDirty = get(settingsDirty);
    if (discardDirty && !window.confirm('Discard unsaved setting changes and start the server?')) return;
    if (get(actionPending)) return;
    actionPending.set(true);
    const startPromise = serverAction('start', true);
    if (page.url.pathname !== '/console') {
      discardDirtyOnNextNavigation = discardDirty;
      try {
        await goto('/console');
      } catch (cause) {
        error = cause instanceof Error ? cause.message : 'Unable to open the Console while starting the Instance.';
      }
    }
    await startPromise;
  }

  async function sendCommand(command: string) {
    actionPending.set(true);
    try {
      await sendServerCommand(command);
      await refreshLogs();
      return true;
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Command failed';
      return false;
    } finally {
      actionPending.set(false);
    }
  }

  const context: ServerContext = {
    instance,
    runtime,
    preparation,
    logs,
    loading,
    actionPending,
    settingsDirty,
    configurationVersion,
    refreshAll,
    refreshInstance,
    initializeInstance,
    reviewInstanceImport,
    confirmInitialization,
    getServerEpoch: () => live.serverEpoch,
    captureLiveRead: () => live.captureRead(),
    prepareInstance,
    serverAction,
    sendCommand
  };
  setContext(serverContextKey, context);

  beforeNavigate(({ from, to, cancel }) => {
    if (discardDirtyOnNextNavigation) {
      discardDirtyOnNextNavigation = false;
      return;
    }
    if (`${from?.url.pathname ?? ''}${from?.url.search ?? ''}` !== `${to?.url.pathname ?? ''}${to?.url.search ?? ''}` && get(settingsDirty)
      && !window.confirm('Discard unsaved setting changes?')) {
      cancel();
    }
  });

  onMount(() => {
    live.setVisible(document.visibilityState === 'visible');
    live.start();
    const instanceTimer = window.setInterval(() => {
      if (document.visibilityState === 'visible') live.requestSync(['instance']);
    }, 30000);
    return () => {
      disposed = true;
      live.dispose();
      window.clearInterval(instanceTimer);
    };
  });

  function visibilityChanged() {
    const visible = document.visibilityState === 'visible';
    live.setVisible(visible);
    if (visible) live.requestSync();
  }
  function refreshWhenVisible() { if (document.visibilityState === 'visible') live.requestSync(); }
</script>

<svelte:document onvisibilitychange={visibilityChanged} />
<svelte:window onfocus={refreshWhenVisible} onpageshow={refreshWhenVisible} />

<svelte:head><title>{$instance.name} | Rootlet</title></svelte:head>

{#if page.url.searchParams.get('action') !== 'import'}
{#key onboardingRequestId}
  <InstanceOnboarding
    instance={$instance}
    runtime={$runtime}
    loading={$loading}
    restart={onboardingRequestId > 0}
    initialImport={onboardingImportSeed}
    onRefresh={refreshInstance}
    onConfigurationSaved={() => configurationVersion.update((value) => value + 1)}
    onGuidedInitialized={promptForEula}
    onDraftSaved={confirmInitialization}
  />
{/key}
{/if}

<div class="app-shell">
  <header class="topbar">
    <div class="brand-block">
      <div class="brand-mark" aria-hidden="true"><Box size={22} strokeWidth={2.4} /></div>
      <div><div class="brand-name">ROOTLET</div><div class="brand-tagline">Instance process control</div></div>
    </div>
    <div class="topbar-actions">
      <button class="icon-button" aria-label="Refresh" title="Refresh" onclick={refreshAll}>
        <RefreshCw size={17} class={$loading || refreshing ? 'spinning' : ''} />
      </button>
      <span data-live-status={transportStatus} style="font-size:9px; color:var(--muted); white-space:nowrap" role="status" title="Live data transport">{transportStatus === 'live' ? 'LIVE' : transportStatus === 'fallback' ? 'HTTP FALLBACK' : transportStatus === 'paused' ? 'PAUSED' : 'CONNECTING'}</span>
      <div class={['status-pill', { online: isOnline, busy: isBusy }]}>
        <span class="status-dot"></span>{$runtime.status.toUpperCase()}
      </div>
    </div>
  </header>

  {#if displayedError}
    <button class="error-banner" onclick={() => { error = ''; readErrors = { instance: '', runtime: '', logs: '', preparation: '' }; }} aria-label="Dismiss error"><span>{displayedError}</span><span>Dismiss</span></button>
  {/if}

  <main class="workspace">
    <aside class="left-rail panel-frame">
      <section class="nav-section">
        <div class="section-label">Rootlet</div>
        <div class="nav-list">
          {#each rootletNav as item (item.id)}
            {@const Icon = item.icon}
            <a class={['nav-item', { active: active === item.id }]} href={item.href} title={`${item.label} - ${item.caption}`}>
              <span class="nav-icon"><Icon size={28} strokeWidth={1.7} /></span><span class="nav-copy"><strong>{item.label}</strong></span>
            </a>
          {/each}
        </div>
      </section>
      {#if driverNav.length > 0}
        <section class="nav-section manage-section">
          <div class="section-label">{$instance.driver.label ?? 'Driver'}</div>
          <div class="nav-list">
            {#each driverNav as item (item.id)}
              {@const Icon = item.icon}
              <a class={['nav-item', { active: active === item.id }]} href={item.href} title={`${item.label} - ${item.caption}`}>
                <span class="nav-icon"><Icon size={28} strokeWidth={1.7} /></span><span class="nav-copy"><strong>{item.label}</strong></span>
              </a>
            {/each}
          </div>
        </section>
      {/if}
      <div class="root-card"><FolderCog size={18} /><div><span>Managed root</span><strong title={$instance.root}>{$instance.root}</strong></div></div>
    </aside>

    <section class="main-panel panel-frame">
      <div class="panel-toolbar">
        <div class="panel-title">
          {#if active === 'console'}<Command size={18} />{:else}<Activity size={18} />{/if}
          <span>{activeItem.label}</span>
        </div>
        <div class="runtime-facts">
          <span><span class="fact-key">PID</span> {$runtime.pid ?? '--'}</span>
          {#each $instance.facts as fact (fact.key)}<span><span class="fact-key">{fact.key}</span> {fact.value}</span>{/each}
        </div>
        <button class={['power-button', { stop: canStop }]} title={isRunning ? canStop ? 'Stop the Instance' : 'The process is not currently owned by Rootlet.' : startDisabledReason} disabled={$actionPending || $runtime.status === 'stopping' || (isRunning ? !canStop : !canStart)} onclick={handlePowerAction}>
          {#if $runtime.status === 'preparing'}
            <RefreshCw size={14} class="spinning" /> Preparing {$preparation?.state === 'running' ? $preparation.percent : 0}%
          {:else if $runtime.status === 'starting'}
            <RefreshCw size={14} class="spinning" /> Starting
          {:else if $runtime.status === 'stopping'}
            <RefreshCw size={14} class="spinning" /> Stopping
          {:else if isRunning}
            <Square size={14} fill="currentColor" /> Stop
          {:else}
            <Play size={15} fill="currentColor" /> Start
          {/if}
        </button>
      </div>
      {@render children()}
    </section>

    <aside class="right-rail">
      {#if showsPlayerMonitor}
        <section class="info-card players-card panel-frame">
          <div class="card-heading">
            <div><span class="section-label">Live roster</span><h2>Players</h2></div>
            <span class={['count-badge', { unavailable: !$runtime.rcon.connected || !$runtime.rcon.playersKnown }]}>
              {$runtime.rcon.connected ? $runtime.rcon.playersKnown ? `${$runtime.rcon.playerCount}/${$runtime.rcon.maxPlayers || $runtime.maxPlayers}` : 'UNKNOWN' : 'NO RCON'}
            </span>
          </div>
          <div class="players-list">
            {#if !$runtime.rcon.enabled}
              <div class="empty-players"><UsersRound size={26} /><span>Live roster unavailable</span><small>Player data requires RCON, but the server can run without it.</small></div>
            {:else if !$runtime.rcon.connected}
              <div class="empty-players"><UsersRound size={26} /><span>Live roster unavailable</span><small>Waiting for the RCON connection.</small></div>
            {:else if !$runtime.rcon.playersKnown}
              <div class="empty-players"><UsersRound size={26} /><span>Player data unavailable</span><small>RCON is connected, but its player-list response could not be read.</small></div>
            {:else if $runtime.players.length > 0}
              {#each $runtime.players as playerName (playerName)}
                <div class="player-row"><div class="avatar">{playerName.slice(0, 2).toUpperCase()}</div><strong>{playerName}</strong></div>
              {/each}
            {:else}
              <div class="empty-players"><UsersRound size={26} /><span>No players online</span><small>The roster updates every few seconds.</small></div>
            {/if}
          </div>
        </section>
      {/if}

      {#if showsPlayerMonitor}
        <section class="readiness-dock panel-frame" aria-label="Setup readiness">
          <div class="readiness-label" title="Setup readiness"><CircleGauge size={15} /><span>Setup</span></div>
          <div class="readiness-icons">
            {#each $instance.readiness as check (check.id)}
              <span
                class={['readiness-item', check.state]}
                data-tooltip={`${check.label}${check.detail ? ` · ${check.detail}` : ''}`}
                role="img"
                aria-label={`${check.label}: ${check.state}`}
              >
                {#if check.state === 'ready'}
                  <Check size={13} />
                {:else if check.state === 'blocked' || check.state === 'missing'}
                  <AlertTriangle size={13} />
                {:else}
                  <CircleDashed size={13} />
                {/if}
                <span></span>
              </span>
            {/each}
            {#if $instance.readiness.length === 0}
              <span class="readiness-item inactive" data-tooltip="Reading managed root" role="img" aria-label="Reading managed root"><CircleDashed size={13} /><span></span></span>
            {/if}
          </div>
        </section>
      {:else}
        <section class="info-card instance-card panel-frame">
            <div class="card-heading">
              <div><span class="section-label">Configuration checks</span><h2>Setup readiness</h2></div>
              <div class="readiness-heading-actions">
                {#if !contractReady}<button type="button" class="restart-wizard" aria-label="Review Instance definition" title="Review the Instance definition without running setup" disabled={isRunning || $actionPending} onclick={initializeInstance}><ListRestart size={14} /></button>{/if}
                <span class={['count-badge', { ready: contractReady }]}>{contractReady ? 'READY' : totalChecks > 0 ? `${readyChecks}/${totalChecks}` : '...'}</span>
              </div>
          </div>
          <div class="contract-card-body">
            <div class="contract-progress" aria-label={`${readyChecks} of ${totalChecks} contract checks ready`}>
              <span style={`width: ${totalChecks > 0 ? (readyChecks / totalChecks) * 100 : 0}%`}></span>
            </div>
            <div class="contract-steps">
              {#each $instance.readiness as check, index (check.id)}
                <article class={['contract-step', check.state, { actionable: check.action }]}>
                  <div class="contract-step-icon">
                    {#if check.state === 'ready'}
                      <Check size={15} />
                    {:else if check.state === 'blocked' || check.state === 'missing'}
                      <AlertTriangle size={15} />
                    {:else}
                      <CircleDashed size={15} />
                    {/if}
                  </div>
                  <div class="contract-step-copy">
                    <span>{check.optional ? 'Optional' : `Stage ${String(index + 1).padStart(2, '0')}`}</span>
                    <strong>{check.label}</strong>
                    {#if check.detail}<p>{check.detail}</p>{/if}
                  </div>
                  {#if check.action}
                    <button class="contract-step-action" type="button" disabled={check.action === 'prepare' && ($actionPending || isRunning)} onclick={() => openQuickSetup(check.action!)} title={`${check.action === 'initialize' ? 'Initialize' : check.action === 'prepare' ? 'Prepare' : check.action === 'configuration' ? 'Edit' : check.state === 'ready' ? 'Review' : 'Quick setup'} ${check.label}`}>
                      <WandSparkles size={12} /> {check.action === 'initialize' ? 'Initialize' : check.action === 'prepare' ? $actionPending ? 'Preparing…' : check.state === 'blocked' ? 'Retry' : 'Prepare' : check.action === 'configuration' ? 'Edit' : check.state === 'ready' ? 'Review' : check.state === 'inactive' ? 'Configure' : 'Set up'}
                    </button>
                  {/if}
                </article>
              {/each}
              {#if totalChecks === 0}
                <article class="contract-step inactive">
                  <div class="contract-step-icon"><CircleDashed size={15} /></div>
                  <div class="contract-step-copy"><span>Inspecting</span><strong>Reading managed root</strong></div>
                </article>
              {/if}
            </div>
            <div class="contract-output">
              <div><span>Driver</span><strong>{$instance.driver.label ?? 'Not selected'}</strong></div>
              <div><span>Target</span><strong title={$instance.launch.target}>{$instance.launch.target ?? 'Unavailable'}</strong></div>
            </div>
          </div>
        </section>
      {/if}
      <div class="version-line"><Power size={13} /> ROOTLET 0.1.0</div>
    </aside>
  </main>
</div>

{#if setupOpen && setupAction}
  <QuickSetupDialog
    action={setupAction}
    {eulaAccepted}
    serverStatus={$runtime.status}
    onClose={() => (setupOpen = false)}
    onSaved={quickSetupSaved}
    onSkipped={quickSetupSkipped}
  />
{/if}

{#if preparationOpen}
  <PreparationPreviewDialog
    instance={$instance}
    runtime={$runtime}
    progress={$preparation}
    preparing={$actionPending}
    onClose={() => (preparationOpen = false)}
    onPrepare={prepareInstance}
  />
{/if}
