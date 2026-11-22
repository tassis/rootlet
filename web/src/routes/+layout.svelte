<script lang="ts">
  import { get, writable } from 'svelte/store';
  import { onMount, setContext } from 'svelte';
  import { beforeNavigate } from '$app/navigation';
  import { page } from '$app/state';
  import '../app.css';
  import {
    Activity,
    Archive,
    Box,
    CircleGauge,
    Command,
    FolderCog,
    Globe2,
    HardDrive,
    KeyRound,
    Play,
    Power,
    RefreshCw,
    RadioTower,
    Settings,
    ShieldCheck,
    Square,
    TerminalSquare,
    UsersRound
  } from '@lucide/svelte';
  import {
    getOverview,
    getRuntime,
    getServerLogs,
    runServerAction,
    sendServerCommand
  } from '#lib/api/rootlet.ts';
  import {
    fallbackOverview,
    fallbackRuntime,
    serverContextKey,
    type Overview,
    type Runtime,
    type ServerContext
  } from '#lib/rootlet.ts';

  let { children } = $props();

  const primaryNav = [
    { id: 'console', href: '/console', label: 'Console', caption: 'Live output', icon: TerminalSquare },
    { id: 'server', href: '/server', label: 'Server', caption: 'Runtime setup', icon: CircleGauge },
    { id: 'backups', href: '/backups', label: 'Backups', caption: 'World archives', icon: Archive }
  ];
  const manageNav = [
    { id: 'players', href: '/players', label: 'Players', caption: 'Access and roles', icon: UsersRound },
    { id: 'access', href: '/access', label: 'Access', caption: 'Lists and operators', icon: KeyRound },
    { id: 'worlds', href: '/worlds', label: 'Worlds', caption: 'Rules and saves', icon: Globe2 },
    { id: 'settings', href: '/settings', label: 'Settings', caption: 'Rootlet options', icon: Settings }
  ];

  const overview = writable<Overview>(fallbackOverview);
  const runtime = writable<Runtime>(fallbackRuntime);
  const logs = writable<string[]>([]);
  const loading = writable(true);
  const actionPending = writable(false);
  const settingsDirty = writable(false);
  let error = $state('');
  let logCursor = 0;
  let runtimeInFlight = false;
  let overviewInFlight = false;
  let logsInFlight = false;

  let active = $derived(page.url.pathname.split('/')[1] || 'console');
  let activeItem = $derived([...primaryNav, ...manageNav].find((item) => item.id === active) ?? primaryNav[0]);
  let isOnline = $derived($runtime.status === 'online');
  let isRunning = $derived($runtime.status !== 'offline');
  let isBusy = $derived($runtime.status === 'starting' || $runtime.status === 'stopping');

  async function refreshOverview() {
    if (overviewInFlight) return;
    overviewInFlight = true;
    try {
      overview.set(await getOverview());
      error = '';
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to reach Rootlet';
    } finally {
      overviewInFlight = false;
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
    try {
      const batch = await getServerLogs(logCursor);
      logCursor = batch.cursor;
      if (batch.reset) {
        logs.set(batch.lines);
      } else if (batch.lines.length > 0) {
        logs.update((current) => [...current, ...batch.lines].slice(-500));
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
    await Promise.all([refreshOverview(), refreshRuntime(), refreshLogs()]);
    loading.set(false);
  }

  async function serverAction(action: 'start' | 'stop') {
    actionPending.set(true);
    try {
      await runServerAction(action);
      await Promise.all([refreshRuntime(), refreshLogs()]);
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Server action failed';
    } finally {
      actionPending.set(false);
    }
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
    overview,
    runtime,
    logs,
    loading,
    actionPending,
    settingsDirty,
    refreshAll,
    refreshOverview,
    serverAction,
    sendCommand
  };
  setContext(serverContextKey, context);

  beforeNavigate(({ from, to, cancel }) => {
    if (from?.url.pathname === '/server' && to?.url.pathname !== '/server' && get(settingsDirty)
      && !window.confirm('Discard unsaved server setting changes?')) {
      cancel();
    }
  });

  onMount(() => {
    refreshAll();
    const runtimeTimer = window.setInterval(() => Promise.all([refreshRuntime(), refreshLogs()]), 2000);
    const overviewTimer = window.setInterval(refreshOverview, 30000);
    return () => {
      window.clearInterval(runtimeTimer);
      window.clearInterval(overviewTimer);
    };
  });
</script>

<svelte:head><title>{$overview.name} | Rootlet</title></svelte:head>

<div class="app-shell">
  <header class="topbar">
    <div class="brand-block">
      <div class="brand-mark" aria-hidden="true"><Box size={22} strokeWidth={2.4} /></div>
      <div><div class="brand-name">ROOTLET</div><div class="brand-tagline">Minecraft server control</div></div>
    </div>
    <div class="instance-heading">
      <div class="eyebrow">Active instance</div>
      <div class="instance-name">{$overview.name}</div>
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
        <div class="section-label">Operations</div>
        <div class="nav-list">
          {#each primaryNav as item (item.id)}
            {@const Icon = item.icon}
            <a class={['nav-item', { active: active === item.id }]} href={item.href} title={`${item.label} - ${item.caption}`}>
              <span class="nav-icon"><Icon size={28} strokeWidth={1.7} /></span><span class="nav-copy"><strong>{item.label}</strong></span>
            </a>
          {/each}
        </div>
      </section>
      <section class="nav-section manage-section">
        <div class="section-label">Manage</div>
        <div class="nav-list">
          {#each manageNav as item (item.id)}
            {@const Icon = item.icon}
            <a class={['nav-item', { active: active === item.id }]} href={item.href} title={`${item.label} - ${item.caption}`}>
              <span class="nav-icon"><Icon size={28} strokeWidth={1.7} /></span><span class="nav-copy"><strong>{item.label}</strong></span>
            </a>
          {/each}
        </div>
      </section>
      <div class="root-card"><FolderCog size={18} /><div><span>Managed root</span><strong title={$overview.root}>{$overview.root}</strong></div></div>
    </aside>

    <section class="main-panel panel-frame">
      <div class="panel-toolbar">
        <div class="panel-title">
          {#if active === 'console'}<Command size={18} />{:else}<Activity size={18} />{/if}
          <span>{activeItem.label}</span>
        </div>
        <div class="runtime-facts">
          <span><span class="fact-key">PID</span> {$runtime.pid ?? '--'}</span>
          <span><span class="fact-key">RAM</span> {$overview.initialMemory} / {$overview.maxMemory}</span>
          <span><span class="fact-key">PORT</span> {$overview.port}</span>
        </div>
        <button class={['power-button', { stop: isRunning }]} disabled={$actionPending || $runtime.status === 'stopping' || (!isRunning && !$overview.jar)} onclick={() => serverAction(isRunning ? 'stop' : 'start')}>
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
      <section class="info-card players-card panel-frame">
        <div class="card-heading">
          <div><span class="section-label">Live</span><h2>Players</h2></div>
          <span class="count-badge">{$runtime.rcon.connected ? $runtime.rcon.playerCount : $runtime.players.length}/{$runtime.maxPlayers || $overview.maxPlayers}</span>
        </div>
        <div class="players-list">
          {#if $runtime.players.length > 0}
            {#each $runtime.players as playerName (playerName)}
              <div class="player-row"><div class="avatar">{playerName.slice(0, 2).toUpperCase()}</div><strong>{playerName}</strong></div>
            {/each}
          {:else}
            <div class="empty-players"><UsersRound size={26} /><span>No players online</span><small>The roster updates with the server.</small></div>
          {/if}
        </div>
      </section>

      <section class="readiness-dock panel-frame" aria-label="Server readiness">
        <div class="readiness-label"><ShieldCheck size={17} /><span>Readiness</span></div>
        <div class="readiness-icons">
          <button type="button" class={['readiness-item', { ready: !!$overview.jar }]} aria-label={$overview.jar ? `Server JAR found: ${$overview.jar}` : 'Server JAR is missing'} data-tooltip={$overview.jar ? `Server JAR: ${$overview.jar}` : 'Server JAR missing. Add one to the managed root.'}><HardDrive size={17} /><span></span></button>
          <button type="button" class={['readiness-item', { ready: $overview.propertiesExists }]} aria-label={$overview.propertiesExists ? 'Server properties found' : 'Server properties are pending'} data-tooltip={$overview.propertiesExists ? 'server.properties found' : 'server.properties will appear after the first launch.'}><Settings size={17} /><span></span></button>
          <button type="button" class={['readiness-item', { ready: $overview.eulaAccepted }]} aria-label={$overview.eulaAccepted ? 'Minecraft EULA accepted' : 'Minecraft EULA acceptance required'} data-tooltip={$overview.eulaAccepted ? 'Minecraft EULA accepted' : 'EULA acceptance is required before the server can run.'}><ShieldCheck size={17} /><span></span></button>
          <button type="button" class={['readiness-item', { ready: $runtime.rcon.connected, inactive: !$runtime.rcon.enabled }]} aria-label={$runtime.rcon.connected ? 'RCON connected' : $runtime.rcon.enabled ? 'RCON connection failed' : 'RCON disabled'} data-tooltip={$runtime.rcon.connected ? `RCON connected at ${$runtime.rcon.address}` : $runtime.rcon.enabled ? `RCON unavailable: ${$runtime.rcon.lastError ?? 'waiting for server'}` : 'RCON disabled. Enable it in server.properties for live player data.'}><RadioTower size={17} /><span></span></button>
        </div>
      </section>
      <div class="version-line"><Power size={13} /> ROOTLET 0.1.0</div>
    </aside>
  </main>
</div>
