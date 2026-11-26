<script lang="ts">
  import { AlertTriangle, RefreshCw, Save, WandSparkles, X } from '@lucide/svelte';
  import {
    getServerSettings,
    saveServerSettings,
    type ServerSettingsDocument
  } from '#lib/providers/minecraft.ts';
  import { invokeProviderAction } from '#lib/api/rootlet.ts';
  import type { QuickSetupAction } from '#lib/rootlet.ts';

  let {
    action,
    eulaAccepted,
    serverStatus,
    onClose,
    onSaved,
    onSkipped
  }: {
    action: QuickSetupAction;
    eulaAccepted: boolean;
    serverStatus: string;
    onClose: () => void;
    onSaved: (action: QuickSetupAction) => Promise<QuickSetupAction | undefined> | QuickSetupAction | undefined;
    onSkipped: (action: QuickSetupAction) => Promise<void> | void;
  } = $props();

  let loading = $state(false);
  let saving = $state(false);
  let error = $state('');
  let settings = $state<ServerSettingsDocument>();
  let acceptedTerms = $state(false);
  let motd = $state('A Minecraft Server');
  let maxPlayers = $state('20');
  let difficulty = $state('easy');
  let gamemode = $state('survival');
  let serverPort = $state('25565');
  let rconEnabled = $state(false);
  let rconPort = $state('25575');
  let rconPassword = $state('');
  let rconInvalid = $derived(action === 'rcon' && rconEnabled && !rconPassword.trim());

  const titles: Record<QuickSetupAction, { eyebrow: string; title: string; description: string }> = {
    server: { eyebrow: 'SERVER BASICS', title: 'Server quick setup', description: 'Update the core multiplayer settings.' },
    eula: { eyebrow: 'MINECRAFT EULA', title: 'Accept the EULA', description: 'Record your acceptance in eula.txt before starting Minecraft.' },
    rcon: { eyebrow: 'OPTIONAL INTEGRATION', title: 'Set up RCON (recommended)', description: 'Enable the live player roster and a remote command channel, or skip this step and continue setup.' }
  };

  function attachDialog(node: HTMLDialogElement) {
    node.showModal();
    void loadAction(action);
    return () => node.close();
  }

  async function loadAction(nextAction: QuickSetupAction) {
    error = '';
    acceptedTerms = nextAction === 'eula' && eulaAccepted;
    if (nextAction === 'eula') return;
    loading = true;
    try {
      applySettings(await getServerSettings());
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to load quick setup';
    } finally {
      loading = false;
    }
  }

  function applySettings(document: ServerSettingsDocument) {
    settings = document;
    motd = document.properties.motd;
    maxPlayers = document.properties['max-players'];
    difficulty = document.properties.difficulty;
    gamemode = document.properties.gamemode;
    serverPort = document.properties['server-port'];
    rconEnabled = document.properties['enable-rcon'] === 'true';
    rconPort = document.properties['rcon.port'];
    rconPassword = document.properties['rcon.password'];
  }

  function closeDialog() {
    if (saving) return;
    onClose();
  }

  async function skipOptionalSetup() {
    if (action !== 'rcon' || saving) return;
    saving = true;
    error = '';
    try {
      await onSkipped(action);
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to continue setup';
    } finally {
      saving = false;
    }
  }

  async function finishSave() {
    const nextAction = await onSaved(action);
    if (nextAction) {
      await loadAction(nextAction);
      return;
    }
    onClose();
  }

  async function saveProperties(kind: 'server' | 'rcon') {
    if (!settings || saving || serverStatus !== 'offline') return;
    saving = true;
    error = '';
    try {
      const properties: Record<string, string> = kind === 'server'
        ? { motd, 'max-players': String(maxPlayers), difficulty, gamemode, 'server-port': String(serverPort) }
        : { 'enable-rcon': String(rconEnabled), 'rcon.port': String(rconPort), 'rcon.password': rconPassword };
      applySettings(await saveServerSettings({ properties, revision: settings.revision }));
      await finishSave();
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to save server configuration';
    } finally {
      saving = false;
    }
  }

  async function acceptEula() {
    if (!acceptedTerms || saving || serverStatus !== 'offline') return;
    saving = true;
    error = '';
    try {
      await invokeProviderAction('accept-eula');
      await finishSave();
    } catch (cause) {
      error = cause instanceof Error ? cause.message : 'Unable to accept the Minecraft EULA';
    } finally {
      saving = false;
    }
  }
</script>

<dialog
  {@attach attachDialog}
  aria-labelledby="quick-setup-title"
  oncancel={(event) => { if (saving) event.preventDefault(); else closeDialog(); }}
  onclick={(event) => { if (event.target === event.currentTarget) closeDialog(); }}
>
  {#if action}
    <div class="shell">
      <header>
        <div class="mark"><WandSparkles size={20} /></div>
        <div><span>{titles[action].eyebrow}</span><h2 id="quick-setup-title">{titles[action].title}</h2><p>{titles[action].description}</p></div>
        <button type="button" class="close" aria-label="Close quick setup" disabled={saving} onclick={closeDialog}><X size={17} /></button>
      </header>
      <div class="body">
        {#if error}<div class="message"><AlertTriangle size={16} /><span>{error}</span></div>{/if}
        {#if loading}
          <div class="loading"><span class="spin"><RefreshCw size={18} /></span> Loading setup</div>
        {:else if action === 'server' && settings}
          <div class="fields">
            <label class="wide"><span>Message of the day</span><input bind:value={motd} disabled={saving} /></label>
            <label><span>Maximum players</span><input type="number" min="1" max="1000" bind:value={maxPlayers} disabled={saving} /></label>
            <label><span>Server port</span><input type="number" min="1" max="65535" bind:value={serverPort} disabled={saving} /></label>
            <label><span>Difficulty</span><select bind:value={difficulty} disabled={saving}><option>peaceful</option><option>easy</option><option>normal</option><option>hard</option></select></label>
            <label><span>Game mode</span><select bind:value={gamemode} disabled={saving}><option>survival</option><option>creative</option><option>adventure</option><option>spectator</option></select></label>
          </div>
        {:else if action === 'rcon' && settings}
          <div class="optional-note"><strong>RCON does not block launch.</strong><span>Rootlet can still send commands through the process console while it owns the server. If enabled, use a strong password and keep the RCON port protected by the host firewall.</span></div>
          <div class="fields">
            <label class="wide checkbox"><input type="checkbox" bind:checked={rconEnabled} disabled={saving} /><span>Enable recommended RCON integration</span></label>
            <label><span>RCON port</span><input type="number" min="1" max="65535" bind:value={rconPort} disabled={saving || !rconEnabled} /></label>
            <label><span>RCON password</span><input type="password" bind:value={rconPassword} disabled={saving || !rconEnabled} aria-invalid={rconInvalid} /></label>
            {#if rconInvalid}<p class="field-error" role="alert">Enter an RCON password, or disable RCON and skip this optional integration.</p>{/if}
          </div>
        {:else if action === 'eula'}
          <label class="consent"><input type="checkbox" bind:checked={acceptedTerms} disabled={saving} /><span>I have read and accept the <a href="https://aka.ms/MinecraftEULA" target="_blank" rel="noreferrer">Minecraft EULA</a>.</span></label>
        {/if}
      </div>
      <footer>
        <button type="button" class="secondary" disabled={saving} onclick={action === 'rcon' ? skipOptionalSetup : closeDialog}>{action === 'rcon' ? 'Skip for now' : 'Cancel'}</button>
        {#if action === 'eula'}
          <button type="button" class="primary" disabled={!acceptedTerms || saving || serverStatus !== 'offline'} onclick={acceptEula}><Save size={14} /> Accept</button>
        {:else}
          <button type="button" class="primary" disabled={!settings || saving || rconInvalid || serverStatus !== 'offline'} onclick={() => saveProperties(action === 'server' ? 'server' : 'rcon')}><Save size={14} /> Save</button>
        {/if}
      </footer>
    </div>
  {/if}
</dialog>

<style>
  dialog { width: min(680px, calc(100vw - 28px)); padding: 0; border: 1px solid var(--line-strong); border-radius: 18px; background: var(--surface); color: var(--text); box-shadow: 0 24px 80px #0009; }
  dialog::backdrop { background: #06080dcc; backdrop-filter: blur(5px); }
  .shell { display: grid; }
  header { display: grid; grid-template-columns: auto 1fr auto; gap: 14px; align-items: start; padding: 22px; border-bottom: 1px solid var(--line); }
  header span { color: var(--accent); font-size: .68rem; font-weight: 800; letter-spacing: .14em; }
  h2 { margin: 4px 0; font-size: 1.1rem; } p { margin: 0; color: var(--muted); font-size: .82rem; }
  .mark { display: grid; place-items: center; width: 40px; height: 40px; border-radius: 12px; background: var(--accent-soft); color: var(--accent); }
  .close, footer button { border: 0; cursor: pointer; }
  .close { padding: 7px; background: transparent; color: var(--muted); }
  .body { min-height: 180px; padding: 22px; }
  .optional-note { display: grid; gap: 5px; margin-bottom: 16px; padding: 12px 14px; border: 1px solid #88a9c633; border-radius: 9px; background: #88a9c60b; }
  .optional-note strong { color: var(--accent); font-size: .78rem; }
  .optional-note span { color: var(--muted); font-size: .72rem; line-height: 1.5; }
  .field-error { grid-column: 1 / -1; color: var(--danger); font-size: .7rem; }
  .fields { display: grid; grid-template-columns: 1fr 1fr; gap: 14px; } .wide { grid-column: 1 / -1; }
  label { display: grid; gap: 7px; color: var(--muted); font-size: .76rem; font-weight: 700; }
  input, select { width: 100%; box-sizing: border-box; padding: 10px 11px; border: 1px solid var(--line); border-radius: 9px; background: var(--surface-raised); color: var(--text); }
  .checkbox, .consent { display: flex; align-items: center; gap: 10px; } .checkbox input, .consent input { width: auto; }
  .message, .loading { display: flex; align-items: center; gap: 9px; padding: 11px; border-radius: 9px; }
  .message { margin-bottom: 14px; background: #dc35451a; color: var(--danger); } .loading { justify-content: center; color: var(--muted); }
  footer { display: flex; justify-content: flex-end; gap: 9px; padding: 16px 22px; border-top: 1px solid var(--line); }
  footer button { display: inline-flex; align-items: center; gap: 7px; padding: 9px 14px; border-radius: 9px; font-weight: 800; }
  .secondary { background: transparent; color: var(--muted); } .primary { background: var(--accent); color: #08100b; } button:disabled { opacity: .45; cursor: not-allowed; }
  .spin { animation: spin 1s linear infinite; } @keyframes spin { to { transform: rotate(360deg); } }
  @media (max-width: 620px) { .fields { grid-template-columns: 1fr; } .wide { grid-column: auto; } }
</style>
