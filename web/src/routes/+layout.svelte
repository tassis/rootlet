<script lang="ts">
  import { get, writable } from 'svelte/store';
  import { onMount, setContext } from 'svelte';
  import { beforeNavigate, goto } from '$app/navigation';
  import { page } from '$app/state';
  import '../app.css';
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
  import {
    getInstance,
    getRuntime,
    getServerLogs,
    runServerAction,
    sendServerCommand
  } from '#lib/api/rootlet.ts';
  import {
    fallbackInstance,
    fallbackRuntime,
    serverContextKey,
    type Instance,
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
  const instance = writable<Instance>(fallbackInstance);
  const runtime = writable<Runtime>(fallbackRuntime);
  const logs = writable<string[]>([]);
  const loading = writable(true);
  const actionPending = writable(false);
  const settingsDirty = writable(false);
  let error = $state('');
  let setupAction = $state<SetupAction>();
  let setupOpen = $state(false);
  let logCursor = 0;
  let logGeneration = 0;
  let suppressNextLogReset = false;
  let runtimeInFlight = false;
  let instanceInFlight = false;
  let logsInFlight = false;
  let discardDirtyOnNextNavigation = false;

  let active = $derived(page.url.pathname.split('/')[1] || 'instance');
  let driverNav = $derived(driverNavOptions.filter((item) => $instance.driver.capabilities.includes(item.capability)));
  let activeItem = $derived([...rootletNav, ...driverNav].find((item) => item.id === active) ?? rootletNav[0]);
  let isOnline = $derived($runtime.status === 'online');
  let isRunning = $derived($runtime.status !== 'offline');
  let isBusy = $derived($runtime.status === 'starting' || $runtime.status === 'stopping');
  let showsPlayerMonitor = $derived(($runtime.pid ?? 0) > 0 || isOnline);
  let contractChecks = $derived($instance.readiness.filter((check) => check.state !== 'inactive'));
  let readyChecks = $derived(contractChecks.filter((check) => check.state === 'ready').length);
  let totalChecks = $derived(contractChecks.length);
  let contractReady = $derived(totalChecks > 0 && readyChecks === totalChecks);

  async function refreshInstance() {
    if (instanceInFlight) return;
    instanceInFlight = true;
    try {
      instance.set(await getInstance());
      error = '';
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to reach Rootlet';
    } finally {
      instanceInFlight = false;
    }
  }

  async function refreshRuntime() {
    if (runtimeInFlight) return;
    runtimeInFlight = true;
    try {
      runtime.set(await getRuntime());
      error = '';
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to reach Rootlet';
    } finally {
      runtimeInFlight = false;
    }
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
    if (isRunning) return;
    setupAction = action;
    setupOpen = true;
  }

  async function refreshLiveState() {
    await Promise.all([refreshRuntime(), refreshLogs()]);
  }

  async function serverAction(action: 'start' | 'stop') {
    actionPending.set(true);
    try {
      await runServerAction(action);
      if (action === 'start') {
        logGeneration++;
        logCursor = 0;
        suppressNextLogReset = true;
        logs.set([]);
      }
      await refreshLiveState();
      return true;
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Server action failed';
      return false;
    } finally {
      actionPending.set(false);
    }
  }

  async function handlePowerAction() {
    if (isRunning) {
      await serverAction('stop');
      return;
    }
    const discardDirty = get(settingsDirty);
    if (discardDirty && !window.confirm('Discard unsaved setting changes and start the server?')) return;
    if (!await serverAction('start')) return;
    discardDirtyOnNextNavigation = discardDirty;
    await goto('/console');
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
    refreshAll,
    refreshInstance,
    serverAction,
    sendCommand
  };
  setContext(serverContextKey, context);

  beforeNavigate(({ from, to, cancel }) => {
    if (discardDirtyOnNextNavigation) {
      discardDirtyOnNextNavigation = false;
      return;
    }
    if (from?.url.pathname !== to?.url.pathname && get(settingsDirty)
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
        <button class={['power-button', { stop: isRunning }]} disabled={$actionPending || $runtime.status === 'stopping' || (!isRunning && !$instance.configured)} onclick={handlePowerAction}>
          {#if $runtime.status === 'stopping'}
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
              <button
                type="button"
                class={['readiness-item', check.state]}
                data-tooltip={`${check.label}${check.detail ? ` · ${check.detail}` : ''}`}
                aria-label={`${check.label}: ${check.state}`}
                aria-disabled="true"
              >
                {#if check.state === 'ready'}
                  <Check size={13} />
                {:else if check.state === 'blocked' || check.state === 'missing'}
                  <AlertTriangle size={13} />
                {:else}
                  <CircleDashed size={13} />
                {/if}
                <span></span>
              </button>
            {/each}
            {#if $instance.readiness.length === 0}
              <button type="button" class="readiness-item inactive" data-tooltip="Reading managed root" aria-label="Reading managed root" aria-disabled="true"><CircleDashed size={13} /><span></span></button>
            {/if}
          </div>
        </section>
      {:else}
        <section class="info-card instance-card panel-frame">
          <div class="card-heading">
            <div><span class="section-label">Configuration checks</span><h2>Setup readiness</h2></div>
            <span class={['count-badge', { ready: contractReady }]}>{contractReady ? 'READY' : totalChecks > 0 ? `${readyChecks}/${totalChecks}` : '...'}</span>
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
                    <span>Stage {String(index + 1).padStart(2, '0')}</span>
                    <strong>{check.label}</strong>
                    {#if check.detail}<p>{check.detail}</p>{/if}
                  </div>
                  {#if check.action}
                    <button class="contract-step-action" type="button" onclick={() => openQuickSetup(check.action!)} title={`${check.state === 'ready' ? 'Review' : 'Quick setup'} ${check.label}`}>
                      <WandSparkles size={12} /> {check.state === 'ready' ? 'Review' : check.state === 'inactive' ? 'Configure' : 'Set up'}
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

<QuickSetupDialog
  action={setupAction}
  open={setupOpen}
  serverStatus={$runtime.status}
  onClose={() => (setupOpen = false)}
  onSaved={refreshInstance}
/>
