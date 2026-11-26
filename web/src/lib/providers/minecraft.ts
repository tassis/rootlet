// Static presentation adapter only. No version catalog or compatibility policy.
import { getProviderSettings, saveProviderSettings } from '#lib/api/rootlet.ts';
import type { InstanceDefinition } from '#lib/rootlet.ts';

export interface SettingOption { value: string; label: string }
export interface SettingField {
  key: string;
  group: string;
  label: string;
  type: 'text' | 'password' | 'number' | 'boolean' | 'select';
  default: string;
  description: string;
  options?: SettingOption[];
  min?: number;
  max?: number;
}
export interface ServerSettingsDocument {
  exists: boolean;
  properties: Record<string, string>;
  fields: SettingField[];
  raw: string;
  revision: string;
  unknownKeys: string[];
  modifiedAt?: string;
}
export interface ServerSettingsUpdate {
  properties?: Record<string, string>;
  raw?: string;
  revision: string;
}
export function getServerSettings() { return getProviderSettings<ServerSettingsDocument>(); }
export function saveServerSettings(update: ServerSettingsUpdate) { return saveProviderSettings<ServerSettingsDocument>(update); }

export function minecraftIdentity(definition: InstanceDefinition | undefined) {
  if (definition?.kind !== 'minecraft-java') return undefined;
  return {
    version: typeof definition.config.version === 'string' ? definition.config.version : '',
    platform: typeof definition.config.platform === 'string' ? definition.config.platform : 'Unknown'
  };
}
