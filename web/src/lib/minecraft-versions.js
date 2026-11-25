/**
 * @param {string} current
 * @param {string[]} catalog
 */
export function minecraftVersionOptions(current, catalog) {
  return current && !catalog.includes(current) ? [current, ...catalog] : catalog;
}

/**
 * @param {string} current
 * @param {string} latestRelease
 * @param {boolean} useLatest
 */
export function selectMinecraftVersion(current, latestRelease, useLatest) {
  return useLatest ? latestRelease : current;
}

/**
 * @param {boolean} initialized
 * @param {string} catalogError
 */
export function minecraftVersionCatalogAllowsSave(initialized, catalogError) {
  return initialized || !catalogError;
}

/**
 * @param {string} platform
 * @param {string | undefined} currentSetupMode
 * @param {{ version: string; platform: string; platformVersion: string | null } | undefined} current
 */
export function externalMinecraftMetadata(platform, currentSetupMode, current) {
  const completeVersionMetadata = current?.version && (platform === 'vanilla' ? current.platformVersion === null : Boolean(current.platformVersion));
  const preserved = currentSetupMode === 'external' && current?.platform === platform && completeVersionMetadata ? current : undefined;
  return {
    version: preserved?.version ?? '',
    platform,
    platformVersion: preserved?.platformVersion ?? null
  };
}
