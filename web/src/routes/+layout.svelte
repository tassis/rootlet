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
  import {
    getInstance,
    getRuntime,
    getServerLogs,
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
  const maxLogSyncPages = 16;
  const logResyncMessage = '[Rootlet] Console history resynchronized; older output exceeded the retained history.';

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
  const { instance, runtime, logs, loading, actionPending, settingsDirty, configurationVersion } = createServerStores();
  let error = $state('');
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
  let runtimeRefreshQueued = false;
  let runtimeRefreshPromise: Promise<void> | undefined;
  let instanceRefreshQueued = false;
  let instanceManifestInspectionQueued = false;
  let instanceRefreshPromise: Promise<void> | undefined;
  let authorityEpoch = 0;
  let pendingInitializationGuidance = false;
  let logsInFlight = false;
  let discardDirtyOnNextNavigation = false;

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

  function refreshInstance(inspectManifest = false): Promise<void> {
    instanceRefreshQueued = true;
    instanceManifestInspectionQueued ||= inspectManifest;
    if (!instanceRefreshPromise) {
      instanceRefreshPromise = (async () => {
        while (instanceRefreshQueued) {
          instanceRefreshQueued = false;
          const inspectQueuedManifest = instanceManifestInspectionQueued;
          const epoch = authorityEpoch;
          instanceManifestInspectionQueued = false;
          try {
            const refreshed = await getInstance(inspectQueuedManifest);
            if (epoch !== authorityEpoch) { instanceRefreshQueued = true; continue; }
            const current = get(instance);
            instance.set(preserveManifestInspection(current, refreshed, inspectQueuedManifest));
            if (pendingInitializationGuidance && refreshed.configuration.state === 'valid') continueInitializationGuidance();
            error = '';
          } catch (cause) {
            error = cause instanceof Error ? cause.message : 'Unable to reach Rootlet';
          }
        }
      })().finally(() => {
        instanceRefreshPromise = undefined;
      });
    }
    return instanceRefreshPromise;
  }

  function refreshRuntime(): Promise<void> {
    runtimeRefreshQueued = true;
    if (!runtimeRefreshPromise) {
      runtimeRefreshPromise = (async () => {
        while (runtimeRefreshQueued) {
          runtimeRefreshQueued = false;
          try {
            runtime.set(await getRuntime());
            error = '';
          } catch (cause) {
            error = cause instanceof Error ? cause.message : 'Unable to reach Rootlet';
          }
        }
      })().finally(() => {
        runtimeRefreshPromise = undefined;
      });
    }
    return runtimeRefreshPromise;
  }

  async function refreshLogs() {
    if (logsInFlight) return;
    logsInFlight = true;
    const generation = logGeneration;
    try {
      let cursor = logCursor;
      let reset = false;
      let received: string[] = [];
      for (let page = 0; page < maxLogSyncPages; page += 1) {
        const batch = await getServerLogs(cursor);
        if (generation !== logGeneration) return;
        cursor = batch.cursor;
        if (batch.reset) {
          reset = true;
          received = [...(suppressNextLogReset ? [] : [logResyncMessage]), ...batch.lines];
          suppressNextLogReset = false;
        } else {
          received.push(...batch.lines);
        }
        if (!batch.hasMore) break;
      }
      logCursor = cursor;
      if (reset) {
        logs.set(received.slice(-maxClientLogLines));
      } else if (received.length > 0) {
        logs.update((current) => [...current, ...received].slice(-maxClientLogLines));
      }
      error = '';
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to load server logs';
    } finally {
      logsInFlight = false;
    }
  }

  async function refreshAll() {
    loading.set(true);
    await Promise.all([refreshInstance(), refreshRuntime(), refreshLogs()]);
    loading.set(false);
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
    await Promise.all([refreshRuntime(), refreshLogs()]);
  }

  async function serverAction(action: 'start' | 'stop', reserved = false) {
    if (!reserved && get(actionPending)) return false;
    if (!reserved) actionPending.set(true);
    if (action === 'start') {
      logGeneration++;
      logCursor = 0;
      suppressNextLogReset = true;
      logs.set([]);
    }
    try {
      await runServerAction(action);
      await Promise.all([refreshLiveState(), refreshInstance()]);
      return true;
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Server action failed';
      await Promise.all([refreshRuntime(), refreshInstance()]);
      return false;
    } finally {
      actionPending.set(false);
    }
  }

  async function prepareInstance() {
    actionPending.set(true);
    try {
      const operation = requestInstancePreparation();
      void refreshRuntime();
      await operation;
      await Promise.all([refreshRuntime(), refreshInstance()]);
      return true;
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Instance preparation failed';
      await Promise.all([refreshRuntime(), refreshInstance()]);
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
    refreshAll();
    const refreshWhenVisible = () => {
      if (document.visibilityState === 'visible') void refreshLiveState();
    };
    const runtimeTimer = window.setInterval(refreshWhenVisible, 2000);
    const instanceTimer = window.setInterval(refreshInstance, 30000);
    document.addEventListener('visibilitychange', refreshWhenVisible);
    window.addEventListener('focus', refreshWhenVisible);
    window.addEventListener('pageshow', refreshWhenVisible);
    return () => {
      window.clearInterval(runtimeTimer);
      window.clearInterval(instanceTimer);
      document.removeEventListener('visibilitychange', refreshWhenVisible);
      window.removeEventListener('focus', refreshWhenVisible);
      window.removeEventListener('pageshow', refreshWhenVisible);
    };
  });
</script>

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
        <RefreshCw size={17} class={$loading ? 'spinning' : ''} />
      </button>
      <div class={['status-pill', { online: isOnline, busy: isBusy }]}>
        <span class="status-dot"></span>{$runtime.status.toUpperCase()}
      </div>
    </div>
  </header>

  {#if error}
    <button class="error-banner" onclick={() => (error = '')} aria-label="Dismiss error"><span>{error}</span><span>Dismiss</span></button>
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
            <RefreshCw size={14} class="spinning" /> Preparing {$runtime.preparation?.percent ?? 0}%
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
            <span class={['count-badge', { unavailable: !$runtime.rcon.connected }]}>
              {$runtime.rcon.connected ? `${$runtime.rcon.playerCount}/${$runtime.rcon.maxPlayers || $runtime.maxPlayers}` : 'NO RCON'}
            </span>
          </div>
          <div class="players-list">
            {#if !$runtime.rcon.enabled}
              <div class="empty-players"><UsersRound size={26} /><span>Live roster unavailable</span><small>Player data requires RCON, but the server can run without it.</small></div>
            {:else if !$runtime.rcon.connected}
              <div class="empty-players"><UsersRound size={26} /><span>Live roster unavailable</span><small>Waiting for the RCON connection.</small></div>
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
    preparing={$actionPending}
    onClose={() => (preparationOpen = false)}
    onPrepare={prepareInstance}
  />
{/if}
