<script lang="ts">
  import { AlertTriangle, Check, RefreshCw, Save, WandSparkles, X } from '@lucide/svelte';
  import {
    acceptMinecraftEULA,
    getInstanceSettings,
    getJavaInventory,
    getServerSettings,
    saveInstanceSettings,
    saveServerSettings,
    type InstanceSettingsDocument,
    type JavaInventory,
    type ServerSettingsDocument
  } from '#lib/api/rootlet.ts';
  import type { SetupAction } from '#lib/rootlet.ts';

  let {
    action,
    open,
    serverStatus,
    onClose,
    onSaved
  }: {
    action?: SetupAction;
    open: boolean;
    serverStatus: string;
    onClose: () => void;
    onSaved: () => Promise<void> | void;
  } = $props();

  let dialog = $state<HTMLDialogElement>();
  let loadedAction = $state<SetupAction>();
  let loadGeneration = 0;
  let loading = $state(false);
  let saving = $state(false);
  let error = $state('');
  let instanceSettings = $state<InstanceSettingsDocument>();
  let inventory = $state<JavaInventory>();
  let serverSettings = $state<ServerSettingsDocument>();
  let acceptedTerms = $state(false);

  let driver = $state<'minecraft-java' | 'custom'>('minecraft-java');
  let launchType = $state<'jar' | 'argfile'>('jar');
  let javaRuntime = $state('auto');
  let jar = $state('server.jar');
  let unixArgsFile = $state('');
  let windowsArgsFile = $state('');
  let initialMemory = $state('1G');
  let maximumMemory = $state('2G');
  let command = $state('');
  let workingDirectory = $state('.');
  let stopCommand = $state('stop');

  let motd = $state('A Minecraft Server');
  let maxPlayers = $state('20');
  let difficulty = $state('easy');
  let gamemode = $state('survival');
  let serverPort = $state('25565');
  let rconEnabled = $state(false);
  let rconPort = $state('25575');
  let rconPassword = $state('');

  const titles: Record<SetupAction, { eyebrow: string; title: string; description: string }> = {
    manifest: { eyebrow: 'ROOTLET MANIFEST', title: 'Instance quick setup', description: 'Create the minimum launch contract Rootlet needs to manage this instance.' },
    driver: { eyebrow: 'PROCESS DRIVER', title: 'Driver quick setup', description: 'Choose how Rootlet validates, starts, and stops this instance.' },
    launch: { eyebrow: 'LAUNCH COMMAND', title: 'Launch quick setup', description: 'Configure the command and target used by the selected driver.' },
    server: { eyebrow: 'SERVER BASICS', title: 'Server quick setup', description: 'Create or update the core multiplayer settings without editing the raw file.' },
    eula: { eyebrow: 'MINECRAFT EULA', title: 'Accept the EULA', description: 'Record your acceptance in eula.txt before starting a Minecraft server.' },
    rcon: { eyebrow: 'REMOTE CONSOLE', title: 'RCON quick setup', description: 'Configure the local console connection Rootlet uses for commands and player status.' }
  };
  let dialogTitle = $derived(action === 'launch'
    ? driver === 'custom' ? 'Custom process command' : 'Minecraft launch command'
    : action ? titles[action].title : 'Quick setup');
  let dialogDescription = $derived(action === 'launch'
    ? driver === 'custom'
      ? 'Set the executable, working directory, and graceful stop command.'
      : 'Set the Java runtime, server artifact, and memory allocation.'
    : action ? titles[action].description : '');
  let editsInstance = $derived(action === 'manifest' || action === 'driver' || action === 'launch');
  let showsDriverChoice = $derived(action === 'manifest' || action === 'driver');
  let showsLaunchFields = $derived(action === 'manifest' || action === 'launch' || (action === 'driver' && driver !== instanceSettings?.driver));

  $effect(() => {
    if (open && action && dialog && !dialog.open) dialog.showModal();
    if (!open && dialog?.open) dialog.close();
  });

  $effect(() => {
    if (!open || !action || action === loadedAction) return;
    loadedAction = action;
    void loadAction(action);
  });

  async function loadAction(nextAction: SetupAction) {
    const generation = ++loadGeneration;
    loading = true;
    error = '';
    acceptedTerms = false;
    instanceSettings = undefined;
    inventory = undefined;
    serverSettings = undefined;
    try {
      if (nextAction === 'manifest' || nextAction === 'driver' || nextAction === 'launch') {
        const [settings, runtimes] = await Promise.all([getInstanceSettings(), getJavaInventory()]);
        if (generation !== loadGeneration || !open || action !== nextAction) return;
        instanceSettings = settings;
        inventory = runtimes;
        driver = settings.driver === 'custom' ? 'custom' : 'minecraft-java';
        launchType = settings.minecraft?.type ?? 'jar';
        javaRuntime = settings.minecraft?.javaRuntime ?? (settings.minecraft?.java ? '__legacy__' : 'auto');
        jar = settings.minecraft?.jar ?? 'server.jar';
        unixArgsFile = settings.minecraft?.unixArgsFile ?? '';
        windowsArgsFile = settings.minecraft?.windowsArgsFile ?? '';
        initialMemory = settings.minecraft?.initialMemory ?? '1G';
        maximumMemory = settings.minecraft?.maximumMemory ?? '2G';
        command = settings.custom?.command ?? '';
        workingDirectory = settings.custom?.workingDirectory ?? '.';
        stopCommand = settings.custom?.stopCommand ?? 'stop';
      } else if (nextAction === 'server' || nextAction === 'rcon') {
        const settings = await getServerSettings();
        if (generation !== loadGeneration || !open || action !== nextAction) return;
        applyServerSettings(settings);
      }
    } catch (cause) {
      if (generation !== loadGeneration || !open || action !== nextAction) return;
      error = cause instanceof Error ? cause.message : 'Unable to load quick setup';
    } finally {
      if (generation === loadGeneration) loading = false;
    }
  }

  function applyServerSettings(settings: ServerSettingsDocument) {
    serverSettings = settings;
    motd = settings.properties.motd;
    maxPlayers = settings.properties['max-players'];
    difficulty = settings.properties.difficulty;
    gamemode = settings.properties.gamemode;
    serverPort = settings.properties['server-port'];
    rconEnabled = settings.properties['enable-rcon'] === 'true';
    rconPort = settings.properties['rcon.port'];
    rconPassword = settings.properties['rcon.password'];
  }

  function closeDialog() {
    if (saving) return;
    loadGeneration += 1;
    loading = false;
    loadedAction = undefined;
    onClose();
  }

  async function finishSave() {
    await onSaved();
    saving = false;
    closeDialog();
  }

  async function saveLaunch() {
    if (!instanceSettings || saving || serverStatus !== 'offline') return;
    saving = true;
    error = '';
    try {
      if (driver === 'minecraft-java') {
        const current = instanceSettings.minecraft;
        instanceSettings = await saveInstanceSettings({
          driver,
          revision: instanceSettings.revision,
          minecraft: {
            type: launchType,
            java: javaRuntime === '__legacy__' ? current?.java : undefined,
            javaRuntime: javaRuntime === '__legacy__' ? undefined : javaRuntime,
            javaVersion: current?.javaVersion,
            jar: launchType === 'jar' ? jar.trim() : undefined,
            unixArgsFile: launchType === 'argfile' ? unixArgsFile.trim() : undefined,
            windowsArgsFile: launchType === 'argfile' ? windowsArgsFile.trim() : undefined,
            initialMemory: initialMemory.trim(),
            maximumMemory: maximumMemory.trim(),
            jvmArgs: current?.jvmArgs ?? [],
            serverArgs: current?.serverArgs ?? ['nogui']
          }
        });
      } else {
        instanceSettings = await saveInstanceSettings({
          driver,
          revision: instanceSettings.revision,
          custom: {
            command: command.trim(),
            args: instanceSettings.custom?.args ?? [],
            workingDirectory: workingDirectory.trim(),
            stopCommand: stopCommand.trim()
          }
        });
      }
      await finishSave();
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to save launch configuration';
    } finally {
      saving = false;
    }
  }

  async function saveProperties(kind: 'server' | 'rcon') {
    if (!serverSettings || saving) return;
    saving = true;
    error = '';
    try {
      const properties: Record<string, string> = kind === 'server'
        ? { motd, 'max-players': String(maxPlayers), difficulty, gamemode, 'server-port': String(serverPort) }
        : { 'enable-rcon': String(rconEnabled), 'rcon.port': String(rconPort), 'rcon.password': rconPassword };
      applyServerSettings(await saveServerSettings({ properties, revision: serverSettings.revision }));
      await finishSave();
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to save server configuration';
    } finally {
      saving = false;
    }
  }

  async function acceptEula() {
    if (!acceptedTerms || saving) return;
    saving = true;
    error = '';
    try {
      await acceptMinecraftEULA();
      await finishSave();
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to accept the Minecraft EULA';
    } finally {
      saving = false;
    }
  }
</script>

<dialog
  bind:this={dialog}
  class="setup-dialog"
  aria-labelledby="quick-setup-title"
  oncancel={(event) => { if (saving) event.preventDefault(); else closeDialog(); }}
  onclick={(event) => { if (event.target === event.currentTarget) closeDialog(); }}
>
  {#if action}
    <div class="setup-shell">
      <header class="setup-head">
        <div class="setup-mark"><WandSparkles size={21} /></div>
        <div><span>{titles[action].eyebrow}</span><h2 id="quick-setup-title">{dialogTitle}</h2><p>{dialogDescription}</p></div>
        <button type="button" aria-label="Close quick setup" disabled={saving} onclick={closeDialog}><X size={17} /></button>
      </header>

      <div class="setup-body">
        {#if error}<div class="setup-message error"><AlertTriangle size={16} /><span>{error}</span></div>{/if}
        {#if loading}
          <div class="setup-loading"><RefreshCw size={18} class="spin" /> Loading setup</div>
        {:else if editsInstance && instanceSettings}
          <div class="setup-fields">
            {#if showsDriverChoice}
              <label class="wide"><span>Driver</span><select bind:value={driver} disabled={saving || serverStatus !== 'offline'}><option value="minecraft-java">Minecraft: Java Edition</option><option value="custom">Custom process</option></select><small>The driver defines process validation and lifecycle behavior.</small></label>
            {/if}
            {#if action === 'driver' && !showsLaunchFields}
              <div class="driver-current wide"><Check size={17} /><div><strong>{driver === 'custom' ? 'Custom Process' : 'Minecraft: Java Edition'} is selected</strong><p>Choose a different driver above to configure its required launch details.</p></div></div>
            {:else if showsLaunchFields && driver === 'minecraft-java'}
              <label><span>Launch method</span><select bind:value={launchType} disabled={saving}><option value="jar">Executable JAR</option><option value="argfile">Loader argument files</option></select></label>
              <label><span>Java runtime</span><select bind:value={javaRuntime} disabled={saving}>
                <option value="auto">Auto · managed first, then system</option>
                {#if javaRuntime === '__legacy__'}<option value="__legacy__">Legacy executable</option>{/if}
                {#each inventory?.runtimes ?? [] as runtime (runtime.id)}<option value={runtime.id} disabled={!runtime.valid}>{runtime.displayName}{runtime.version ? ` · ${runtime.version}` : ''}</option>{/each}
              </select></label>
              {#if launchType === 'jar'}
                <label class="wide"><span>Server JAR</span><input bind:value={jar} disabled={saving} placeholder="server.jar" /><small>Path relative to the managed root.</small></label>
              {:else}
                <label><span>Unix argument file</span><input bind:value={unixArgsFile} disabled={saving} /></label>
                <label><span>Windows argument file</span><input bind:value={windowsArgsFile} disabled={saving} /></label>
              {/if}
              <label><span>Initial memory</span><input bind:value={initialMemory} disabled={saving} placeholder="1G" /></label>
              <label><span>Maximum memory</span><input bind:value={maximumMemory} disabled={saving} placeholder="2G" /></label>
            {:else if showsLaunchFields}
              <label class="wide"><span>Command</span><input bind:value={command} disabled={saving} placeholder="bin/server" /><small>Direct executable path; no shell expansion.</small></label>
              <label><span>Working directory</span><input bind:value={workingDirectory} disabled={saving} placeholder="." /></label>
              <label><span>Stop command</span><input bind:value={stopCommand} disabled={saving} placeholder="stop" /></label>
            {/if}
          </div>
        {:else if action === 'server' && serverSettings}
          {#if !serverSettings.exists}<div class="setup-note">Saving creates <code>server.properties</code> with secure local permissions. Minecraft supplies defaults for properties not listed here.</div>{/if}
          <div class="setup-fields">
            <label class="wide"><span>Server description</span><input bind:value={motd} disabled={saving} /></label>
            <label><span>Maximum players</span><input bind:value={maxPlayers} type="number" min="1" max="1000" disabled={saving} /></label>
            <label><span>Server port</span><input bind:value={serverPort} type="number" min="1" max="65535" disabled={saving} /></label>
            <label><span>Difficulty</span><select bind:value={difficulty} disabled={saving}><option value="peaceful">Peaceful</option><option value="easy">Easy</option><option value="normal">Normal</option><option value="hard">Hard</option></select></label>
            <label><span>Default game mode</span><select bind:value={gamemode} disabled={saving}><option value="survival">Survival</option><option value="creative">Creative</option><option value="adventure">Adventure</option><option value="spectator">Spectator</option></select></label>
          </div>
        {:else if action === 'rcon' && serverSettings}
          {#if !serverSettings.exists}<div class="setup-note">Saving creates <code>server.properties</code> before the first server start.</div>{/if}
          <div class="setup-fields">
            <label class="toggle-field wide"><span><strong>Enable RCON</strong><small>Rootlet connects only through 127.0.0.1, but the server port should still be firewalled.</small></span><input bind:checked={rconEnabled} type="checkbox" disabled={saving} /></label>
            <label><span>RCON port</span><input bind:value={rconPort} type="number" min="1" max="65535" disabled={saving || !rconEnabled} /></label>
            <label><span>RCON password</span><input bind:value={rconPassword} type="password" autocomplete="new-password" disabled={saving || !rconEnabled} /></label>
          </div>
        {:else if action === 'eula'}
          <div class="eula-card">
            <AlertTriangle size={20} />
            <div><strong>This action records <code>eula=true</code>.</strong><p>Only accept after reading the <a href="https://aka.ms/MinecraftEULA" target="_blank" rel="noreferrer">Minecraft End User License Agreement</a>.</p></div>
          </div>
          <label class="eula-confirm"><input bind:checked={acceptedTerms} type="checkbox" disabled={saving} /><span>I have read and accept the Minecraft EULA.</span></label>
        {/if}
      </div>

      <footer class="setup-actions">
        <button type="button" class="secondary" disabled={saving} onclick={closeDialog}>Cancel</button>
        {#if editsInstance}
          <button type="button" class="primary" disabled={loading || saving || !instanceSettings || serverStatus !== 'offline'} onclick={saveLaunch}><Save size={14} /> {saving ? 'Saving' : 'Save'}</button>
        {:else if action === 'server'}
          <button type="button" class="primary" disabled={loading || saving || !serverSettings} onclick={() => saveProperties('server')}><Save size={14} /> {saving ? 'Saving' : 'Save'}</button>
        {:else if action === 'rcon'}
          <button type="button" class="primary" disabled={loading || saving || !serverSettings || (rconEnabled && rconPassword.trim() === '')} onclick={() => saveProperties('rcon')}><Save size={14} /> {saving ? 'Saving' : 'Save'}</button>
        {:else}
          <button type="button" class="primary" disabled={saving || !acceptedTerms} onclick={acceptEula}><Check size={14} /> {saving ? 'Saving' : 'Accept EULA'}</button>
        {/if}
      </footer>
    </div>
  {/if}
</dialog>

<style>
  .setup-dialog { width: min(680px, calc(100vw - 28px)); max-height: min(760px, calc(100vh - 28px)); padding: 0; overflow: hidden; border: 1px solid var(--line-bright); border-radius: 12px; color: var(--text); background: #171a1d; box-shadow: 0 24px 80px rgba(0, 0, 0, 0.58); }
  .setup-dialog::backdrop { background: rgba(7, 9, 11, 0.76); backdrop-filter: blur(3px); }
  .setup-shell { max-height: min(760px, calc(100vh - 28px)); display: flex; flex-direction: column; }
  .setup-head { padding: 17px 18px; display: grid; grid-template-columns: 42px minmax(0, 1fr) 32px; align-items: start; gap: 12px; border-bottom: 1px solid var(--line); background: linear-gradient(120deg, rgba(77, 111, 139, 0.14), transparent 58%); }
  .setup-mark { width: 42px; height: 42px; display: grid; place-items: center; border: 1px solid rgba(136, 169, 198, 0.27); border-radius: 9px; color: #b2c9db; background: rgba(91, 128, 160, 0.12); }
  .setup-head span { color: var(--accent); font: 700 8px ui-monospace, monospace; letter-spacing: 0.08em; }
  .setup-head h2 { margin: 4px 0 3px; color: var(--paper); font-size: 18px; font-weight: 660; }
  .setup-head p { margin: 0; color: var(--muted); font-size: 10px; line-height: 1.5; }
  .setup-head > button { width: 32px; height: 32px; display: grid; place-items: center; border: 1px solid var(--line); border-radius: 7px; color: #8e99a2; background: #202428; cursor: pointer; }
  .setup-head > button:disabled { opacity: 0.4; }
  .setup-body { min-height: 160px; padding: 18px; overflow-y: auto; }
  .setup-loading { min-height: 180px; display: flex; align-items: center; justify-content: center; gap: 8px; color: var(--muted); font-size: 11px; }
  .setup-message { margin-bottom: 12px; padding: 10px 11px; display: flex; align-items: center; gap: 8px; border: 1px solid; border-radius: 7px; font-size: 10px; }
  .setup-message.error { color: #daa091; border-color: rgba(201, 130, 112, 0.3); background: rgba(125, 70, 57, 0.12); }
  .setup-note { margin-bottom: 12px; padding: 10px 11px; border: 1px solid rgba(136, 169, 198, 0.2); border-radius: 7px; color: #91a6b7; background: rgba(77, 111, 139, 0.08); font-size: 10px; line-height: 1.5; }
  .setup-note code, .eula-card code { color: #c3d1db; }
  .driver-current { padding: 13px; display: flex; align-items: flex-start; gap: 10px; border: 1px solid rgba(139, 174, 106, 0.22); border-radius: 8px; color: #a9c98b; background: rgba(83, 117, 60, 0.08); }
  .driver-current :global(svg) { flex: 0 0 auto; }
  .driver-current strong { color: #cbd9bf; font-size: 10px; }
  .driver-current p { margin: 4px 0 0; color: #829078; font-size: 9px; line-height: 1.5; }
  .setup-fields { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 11px; }
  .setup-fields label { min-width: 0; padding: 12px; display: flex; flex-direction: column; gap: 7px; border: 1px solid var(--line); border-radius: 8px; background: #1c2024; }
  .setup-fields .wide { grid-column: 1 / -1; }
  .setup-fields label > span { color: #d0d6dc; font-size: 10px; font-weight: 660; }
  .setup-fields input, .setup-fields select { width: 100%; height: 37px; padding: 0 10px; border: 1px solid var(--line-bright); border-radius: 6px; outline: 0; color: #e0e5e9; background: #15181b; font: 10px ui-monospace, monospace; }
  .setup-fields input:focus, .setup-fields select:focus { border-color: rgba(136, 169, 198, 0.55); }
  .setup-fields input:disabled, .setup-fields select:disabled { opacity: 0.48; }
  .setup-fields small { color: #7f8992; font-size: 9px; line-height: 1.45; }
  .setup-fields .toggle-field { min-height: 72px; flex-direction: row; align-items: center; justify-content: space-between; gap: 16px; }
  .toggle-field > span { display: flex; flex-direction: column; gap: 5px; }
  .toggle-field input { width: 18px; height: 18px; flex: 0 0 auto; accent-color: var(--green); }
  .eula-card { padding: 14px; display: flex; align-items: flex-start; gap: 11px; border: 1px solid rgba(201, 130, 112, 0.24); border-radius: 8px; color: #c89687; background: rgba(125, 70, 57, 0.09); }
  .eula-card :global(svg) { flex: 0 0 auto; }
  .eula-card strong { color: #d8c0b9; font-size: 11px; }
  .eula-card p { margin: 6px 0 0; color: #a78d85; font-size: 10px; line-height: 1.55; }
  .eula-card a { color: #b9cddd; }
  .eula-confirm { margin-top: 12px; padding: 12px 14px; display: flex; align-items: center; gap: 9px; border: 1px solid var(--line); border-radius: 8px; color: #cbd2d8; background: #1c2024; font-size: 10px; }
  .eula-confirm input { accent-color: var(--green); }
  .setup-actions { padding: 12px 18px; display: flex; justify-content: flex-end; gap: 8px; border-top: 1px solid var(--line); background: rgba(255, 255, 255, 0.012); }
  .setup-actions button { height: 36px; padding: 0 13px; display: flex; align-items: center; justify-content: center; gap: 7px; border: 1px solid var(--line-bright); border-radius: 7px; color: #b7bec6; background: #252a2f; cursor: pointer; font-size: 10px; font-weight: 680; }
  .setup-actions button.primary { color: #18232d; border-color: transparent; background: var(--accent); }
  .setup-actions button:disabled { opacity: 0.38; cursor: not-allowed; }
  .setup-dialog :global(.spin) { animation: spin 0.8s linear infinite; }
  @keyframes spin { to { transform: rotate(360deg); } }
  @media (max-width: 560px) {
    .setup-dialog { width: calc(100vw - 16px); max-height: calc(100vh - 16px); }
    .setup-shell { max-height: calc(100vh - 16px); }
    .setup-head { padding: 14px; grid-template-columns: 38px minmax(0, 1fr) 30px; gap: 9px; }
    .setup-mark { width: 38px; height: 38px; }
    .setup-body { padding: 13px; }
    .setup-fields { grid-template-columns: minmax(0, 1fr); }
    .setup-fields .wide { grid-column: auto; }
    .setup-actions { padding: 10px 13px; }
    .setup-actions button { flex: 1; padding-inline: 8px; }
  }
</style>
