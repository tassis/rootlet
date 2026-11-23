<script lang="ts">
  import { getContext } from 'svelte';
  import InstanceSettings from '#components/InstanceSettings.svelte';
  import { serverContextKey, type ServerContext } from '#lib/rootlet.ts';

  const { settingsDirty, refreshInstance } = getContext<ServerContext>(serverContextKey);
</script>

<InstanceSettings
  onDirtyChange={(dirty) => settingsDirty.set(dirty)}
  onSaved={refreshInstance}
/>
