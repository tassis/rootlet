<script lang="ts">
  import { getContext } from 'svelte';
  import { Send } from '@lucide/svelte';
  import { serverContextKey, type ServerContext } from '#lib/rootlet.ts';

  const { overview, runtime, logs, actionPending, sendCommand } = getContext<ServerContext>(serverContextKey);
  let command = $state('');
  let consoleElement = $state<HTMLDivElement>();
  let followingTail = $state(true);

  let isOnline = $derived($runtime.status === 'online');
  let logCount = $derived($logs.length);

  $effect(() => {
    logCount;
    if (!followingTail || !consoleElement) return;
    const frame = requestAnimationFrame(() => consoleElement?.scrollTo({ top: consoleElement.scrollHeight }));
    return () => cancelAnimationFrame(frame);
  });

  function trackScroll() {
    if (!consoleElement) return;
    followingTail = consoleElement.scrollHeight - consoleElement.scrollTop - consoleElement.clientHeight < 48;
  }

  async function submit() {
    const value = command.trim();
    if (!value || !isOnline) return;
    if (await sendCommand(value)) command = '';
  }
</script>

<div class="console" bind:this={consoleElement} onscroll={trackScroll}>
  {#if $logs.length > 0}
    {#each $logs as line, index (index)}<div class="log-line">{line || ' '}</div>{/each}
  {:else}
    <div class="empty-console">
      <div class={['server-glyph', { online: isOnline }]}>
        <div class="cube-top"></div><div class="cube-left"></div><div class="cube-right"></div>
      </div>
      <div class="empty-kicker">{isOnline ? 'Process active' : $runtime.status === 'starting' ? 'Starting server' : 'Process at rest'}</div>
      <h2>{isOnline ? 'Waiting for server output' : $runtime.status === 'starting' ? 'Preparing your world' : 'Your world is quiet'}</h2>
      <p>
        {#if !$overview.jar}
          Place a server JAR in this directory to make it available here.
        {:else if $runtime.status === 'starting'}
          Java is running. Rootlet is waiting for the server console or RCON.
        {:else if !isOnline}
          Ready to launch <code>{$overview.jar}</code> from the managed root.
        {:else}
          Rootlet is connected. New console lines will appear automatically.
        {/if}
      </p>
    </div>
  {/if}
</div>

<form class="command-bar" onsubmit={(event) => { event.preventDefault(); submit(); }}>
  <span class="prompt-mark">&gt;_</span>
  <input bind:value={command} disabled={!isOnline} placeholder={isOnline ? 'Enter a Minecraft command' : 'Start the server to use the console'} />
  <button disabled={!isOnline || !command.trim() || $actionPending} aria-label="Send command"><Send size={17} /></button>
</form>
