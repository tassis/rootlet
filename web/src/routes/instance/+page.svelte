<script lang="ts">
  import { getContext } from 'svelte';
  import { goto } from '$app/navigation';
  import { page } from '$app/state';
  import { Box, WandSparkles } from '@lucide/svelte';
  import InstanceConfiguration from '#components/InstanceConfiguration.svelte';
  import InstanceManifestDialog from '#components/InstanceManifestDialog.svelte';
  import { serverContextKey, type ServerContext } from '#lib/rootlet.ts';
  import type { BootstrapConfirmation } from '#lib/api/rootlet.ts';

  const { instance, runtime, loading, settingsDirty, configurationVersion, refreshInstance, initializeInstance, confirmInitialization } = getContext<ServerContext>(serverContextKey);
  let frozenRevision = $state<string | null>(null);
  let configurationKey = $derived(`${$configurationVersion}:${frozenRevision ?? $instance.configuration.revision ?? 'absent'}`);

  function configurationDirtyChanged(dirty: boolean) {
    if (dirty && frozenRevision === null) frozenRevision = $instance.configuration.revision;
    if (!dirty) frozenRevision = null;
    settingsDirty.set(dirty);
  }

  async function configurationSaved(confirmation?: BootstrapConfirmation) {
    if (confirmation) confirmInitialization(confirmation);
    await refreshInstance();
  }
</script>

<svelte:head><title>Instance deployment | Rootlet</title></svelte:head>

{#if $loading}
  <div class="instance-empty"><div class="empty-icon muted"><Box size={32} /></div><div class="eyebrow">INSTANCE DEFINITION</div><h2>Inspecting the managed root</h2><p>Rootlet is checking for a local Instance definition.</p></div>
{:else if !$instance.configuration.exists}
  <div class="instance-empty">
    <div class="empty-icon"><Box size={32} /></div>
    <div class="eyebrow">INSTANCE NOT INITIALIZED</div>
    <h2>Define what Rootlet should manage</h2>
    <p>{#if $instance.initialization.state === 'manifest-detected'}Rootlet found <code>instance.toml</code>, but it has not been imported. Initialize this Instance to review the detected file or choose another setup method.{:else}No local Instance definition exists yet. Initialize when you are ready to choose a game and launch method; you can continue exploring Rootlet first.{/if}</p>
    <button type="button" onclick={initializeInstance}><WandSparkles size={15} /> Initialize Instance</button>
    <button type="button" onclick={() => goto('/instance?action=import')}>Import declaration</button>
  </div>
{:else}
  {#key configurationKey}
    <InstanceConfiguration
      serverStatus={$runtime.status}
      instance={$instance}
      onDirtyChange={configurationDirtyChanged}
      onSaved={configurationSaved}
    />
  {/key}
{/if}

{#if !$instance.configuration.exists && page.url.searchParams.get('action') === 'import'}
  <InstanceManifestDialog mode="import" serverStatus={$runtime.status} detectedManifest={$instance.initialization.manifestExists} onClose={() => { void goto('/instance', { replace: true }); }} onSaved={configurationSaved} />
{/if}

<style>
  .instance-empty { flex: 1; min-height: 0; padding: 36px; display: flex; flex-direction: column; align-items: center; justify-content: center; text-align: center; background: radial-gradient(circle at center, rgba(136, 169, 198, 0.07), transparent 38%), var(--console); }
  .empty-icon { display: grid; place-items: center; width: 76px; height: 76px; margin-bottom: 18px; border: 1px solid #88a9c633; border-radius: 18px; color: var(--accent); background: #88a9c60d; box-shadow: 0 18px 54px #0005; }
  .empty-icon.muted { color: var(--muted); border-color: var(--line); background: transparent; }
  .eyebrow { color: var(--accent); font-size: .67rem; font-weight: 800; letter-spacing: .14em; }
  h2 { margin: 9px 0; color: var(--paper); font-size: clamp(24px, 3vw, 34px); font-weight: 580; line-height: 1.2; letter-spacing: -.025em; }
  p { max-width: 540px; margin: 0; color: #89929c; font-size: 13px; line-height: 1.7; }
  code { color: #a8b8c7; font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; }
  button { margin-top: 24px; display: inline-flex; align-items: center; gap: 7px; padding: 10px 15px; border: 1px solid var(--accent); border-radius: 8px; color: #18232d; background: var(--accent); cursor: pointer; font-size: 12px; font-weight: 800; }
  button:hover { filter: brightness(1.08); }
  @media (max-width: 640px) { .instance-empty { min-height: 430px; padding: 24px; } .empty-icon { width: 66px; height: 66px; } h2 { font-size: 23px; } }
</style>
