<script lang="ts">
  import { getContext } from 'svelte';
  import ServerSettings from '#components/ServerSettings.svelte';
  import { serverContextKey, type ServerContext } from '#lib/rootlet.ts';

  const { runtime, settingsDirty, refreshInstance } = getContext<ServerContext>(serverContextKey);
</script>

<ServerSettings
  serverStatus={$runtime.status}
  onDirtyChange={(dirty) => settingsDirty.set(dirty)}
  onSaved={refreshInstance}
/>
