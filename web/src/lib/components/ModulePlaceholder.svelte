<script lang="ts">
  import { Database } from '@lucide/svelte';

  let { label }: { label: string } = $props();
</script>

<div class="module-placeholder">
  <div class="module-icon"><Database size={30} /></div>
  <div class="eyebrow">MODULE PLACEHOLDER</div>
  <h2>{label}</h2>
  <p>The layout is reserved for this management module. Its behavior will be added after the server lifecycle foundation is stable.</p>
  <a href="/console">Return to console</a>
</div>
