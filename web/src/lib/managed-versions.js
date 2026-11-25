import catalog from './managed-version-catalog.json' with { type: 'json' };

/** @typedef {'vanilla' | 'fabric' | 'neoforge' | 'forge'} ManagedPlatform */
/** @type {Record<'fabric' | 'neoforge', Record<string, string[]>>} */
const platformCatalogs = catalog.platforms;

/**
 * @param {string} current
 * @param {string[]} options
 */
function preserveCurrent(current, options) {
  return current && !options.includes(current) ? [current, ...options] : options;
}

/**
 * Return maintained Minecraft choices for a managed platform.
 * Vanilla remains provider-driven; modloaders use the checked-in compatibility catalog.
 * @param {string} current
 * @param {string[]} providerCatalog
 * @param {ManagedPlatform} platform
 */
export function managedMinecraftVersionOptions(current, providerCatalog, platform) {
  if (platform === 'vanilla') return preserveCurrent(current, providerCatalog);
  if (platform !== 'fabric' && platform !== 'neoforge') return preserveCurrent(current, []);
  const compatibility = platformCatalogs[platform];
  const maintained = catalog.minecraft.filter((version) => Object.hasOwn(compatibility, version));
  const available = providerCatalog.length > 0 ? maintained.filter((version) => providerCatalog.includes(version)) : maintained;
  return preserveCurrent(current, available);
}

/**
 * @param {ManagedPlatform} platform
 * @param {string} minecraftVersion
 * @param {string} current
 */
export function managedPlatformVersionOptions(platform, minecraftVersion, current = '') {
  if (platform === 'vanilla' || platform === 'forge') return preserveCurrent(current, []);
  const options = platformCatalogs[platform][minecraftVersion] ?? [];
  return preserveCurrent(current, options);
}

/**
 * @param {ManagedPlatform} platform
 * @param {string} currentMinecraftVersion
 * @param {string[]} providerCatalog
 */
export function preferredManagedMinecraftVersion(platform, currentMinecraftVersion, providerCatalog) {
  const options = managedMinecraftVersionOptions('', providerCatalog, platform);
  return options.includes(currentMinecraftVersion) ? currentMinecraftVersion : options[0] ?? '';
}

/**
 * @param {ManagedPlatform} platform
 * @param {string} minecraftVersion
 * @param {string} currentPlatformVersion
 */
export function preferredManagedPlatformVersion(platform, minecraftVersion, currentPlatformVersion) {
  const options = managedPlatformVersionOptions(platform, minecraftVersion);
  return options.includes(currentPlatformVersion) ? currentPlatformVersion : options[0] ?? '';
}

export const managedVersionCatalogUpdatedAt = catalog.updatedAt;
