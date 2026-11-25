import type {
  Diagnostic,
  Instance,
  InstanceDefinition,
  InstanceLocalState,
  LogBatch,
  ReadinessCheck,
  Runtime
} from '#lib/rootlet.ts';
import { apiRequest } from '#lib/api/client.ts';

export interface SettingOption {
  value: string;
  label: string;
}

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

export interface InstanceConfigurationDocument {
  state: 'absent' | 'valid' | 'error';
  exists: boolean;
  definition: InstanceDefinition | null;
  local: InstanceLocalState | null;
  revision: string | null;
  configurationPath: string;
  diagnostics: Diagnostic[];
}

export interface InstanceConfigurationUpdate {
  expectedExists: boolean;
  revision: string | null;
  definition: InstanceDefinition;
  local: InstanceLocalState;
}

export interface InstanceExportPreview {
  content: string;
  localRevision: string;
  destinationExists: boolean;
  destinationRevision: string | null;
}

export interface InstanceExportOverwrite {
  localRevision: string;
  expectedDestinationExists: boolean;
  destinationRevision: string | null;
  confirmOverwrite: true;
}

export interface ScriptCandidate {
  path: string;
  platform: 'unix' | 'windows';
}

export interface RootletJavaSettings {
  managedDirectory: string;
  effectiveManagedDirectory: string;
  usesDefault: boolean;
}

export interface RootletSettingsDocument {
  java: RootletJavaSettings;
  revision: string;
  configurationPath: string;
}

export interface RootletSettingsUpdate {
  java: Pick<RootletJavaSettings, 'managedDirectory'>;
  revision: string;
}

export interface JavaRelease {
  major: number;
  releaseName: string;
  version: string;
  packageName?: string;
}

export interface JavaRuntimeDescriptor {
  id: string;
  displayName: string;
  vendor?: string;
  version?: string;
  major?: number;
  source: 'managed' | 'system';
  valid: boolean;
  unavailableReason?: 'probe-failed' | 'unavailable';
  architecture?: string;
  installedRelease?: JavaRelease;
  availableRelease?: JavaRelease;
}

export interface JavaInventory {
  runtimes: JavaRuntimeDescriptor[];
}

export interface JavaCatalog {
  availableReleases: number[];
  availableLtsReleases: number[];
  mostRecentFeatureRelease: number;
  mostRecentLts: number;
  tipVersion: number;
}

export interface MinecraftVersionCatalog {
  latestRelease: string;
  versions: string[];
  stale: boolean;
}

type APIReadinessCheck = Omit<ReadinessCheck, 'action'> & { action?: ReadinessCheck['action'] | 'bootstrap' };
type APIInstance = Omit<Instance, 'readiness'> & { readiness: APIReadinessCheck[] };

const routes = {
  instance: '/api/v1/instance',
  rootletSettings: '/api/v1/settings',
  instanceConfiguration: '/api/v1/instance/configuration',
  instanceBootstrap: '/api/v1/instance/bootstrap',
  instanceExport: '/api/v1/instance/export',
  scriptCandidates: '/api/v1/instance/script-candidates',
  javaInventory: '/api/v1/java/inventory',
  javaCatalog: '/api/v1/java/catalog',
  javaInstall: '/api/v1/java/install',
  minecraftVersions: '/api/v1/minecraft/versions',
  runtime: '/api/v1/instance/runtime',
  prepare: '/api/v1/instance/prepare',
  logs: (after: number) => `/api/v1/instance/logs?${new URLSearchParams({ after: String(after) })}`,
  action: (action: 'start' | 'stop') => `/api/v1/instance/${action}`,
  command: '/api/v1/instance/command',
  serverSettings: '/api/v1/configuration',
  acceptEula: '/api/v1/setup/eula'
};

export function getInstance(inspectManifest = false) {
  const target = inspectManifest ? `${routes.instance}?${new URLSearchParams({ inspectManifest: 'true' })}` : routes.instance;
  return apiRequest<APIInstance>(target, undefined, 'Instance request failed').then((instance): Instance => ({
    ...instance,
    readiness: instance.readiness.map((check): ReadinessCheck => ({
      ...check,
      action: check.action === 'bootstrap' ? 'initialize' : check.action
    }))
  }));
}

export function getInstanceConfiguration() {
  return apiRequest<InstanceConfigurationDocument>(routes.instanceConfiguration, undefined, 'Unable to load instance configuration');
}

export function saveInstanceConfiguration(update: InstanceConfigurationUpdate) {
  return apiRequest<InstanceConfigurationDocument>(routes.instanceConfiguration, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(update)
  }, 'Unable to save instance configuration');
}

export type InstanceBootstrapRequest = { source: 'root'; javaRuntime?: string } | { source: 'upload'; content: string; javaRuntime?: string };

export function bootstrapInstance(request: InstanceBootstrapRequest) {
  return apiRequest<{ configuration: InstanceConfigurationDocument; readiness: ReadinessCheck[] }>(routes.instanceBootstrap, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(request)
  }, 'Unable to initialize the instance');
}

export function getInstanceExport() {
  return apiRequest<InstanceExportPreview>(routes.instanceExport, undefined, 'Unable to preview instance export');
}

export function overwriteInstanceExport(request: InstanceExportOverwrite) {
  return apiRequest<InstanceExportPreview>(routes.instanceExport, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(request)
  }, 'Unable to overwrite instance.toml');
}

export function downloadInstanceExport(preview: InstanceExportPreview, filename = 'instance.toml') {
  const url = URL.createObjectURL(new Blob([preview.content], { type: 'application/toml;charset=utf-8' }));
  const anchor = document.createElement('a');
  anchor.href = url;
  anchor.download = filename;
  anchor.click();
  URL.revokeObjectURL(url);
}

export function getScriptCandidates() {
  return apiRequest<{ candidates: ScriptCandidate[] }>(routes.scriptCandidates, undefined, 'Unable to discover launch scripts');
}

export function getRootletSettings() {
  return apiRequest<RootletSettingsDocument>(routes.rootletSettings, undefined, 'Unable to load Rootlet settings');
}

export function saveRootletSettings(update: RootletSettingsUpdate) {
  return apiRequest<RootletSettingsDocument>(routes.rootletSettings, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(update)
  }, 'Unable to save Rootlet settings');
}

export function getJavaInventory() {
  return apiRequest<JavaInventory>(routes.javaInventory, undefined, 'Unable to scan Java runtimes');
}

export function getJavaCatalog() {
  return apiRequest<JavaCatalog>(routes.javaCatalog, undefined, 'Unable to load the Temurin catalog');
}

export function installJavaRuntime(major: number) {
  return apiRequest<JavaRuntimeDescriptor>(routes.javaInstall, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ major })
  }, `Unable to install Temurin ${major}`);
}

export function getMinecraftVersions() {
  return apiRequest<MinecraftVersionCatalog>(routes.minecraftVersions, undefined, 'Unable to load Minecraft releases from Mojang');
}

export function getRuntime() {
  return apiRequest<Runtime>(routes.runtime, undefined, 'Runtime request failed');
}

export function getServerLogs(after: number) {
  return apiRequest<LogBatch>(routes.logs(after), undefined, 'Log request failed');
}

export function runServerAction(action: 'start' | 'stop') {
  return apiRequest<{ message: string }>(routes.action(action), { method: 'POST' }, `${action} failed`);
}

export function prepareInstance() {
  return apiRequest<{ message: string }>(routes.prepare, { method: 'POST' }, 'Preparation failed');
}

export function sendServerCommand(command: string) {
  return apiRequest<{ message: string }>(routes.command, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ command })
  }, 'Command failed');
}

export function getServerSettings() {
  return apiRequest<ServerSettingsDocument>(routes.serverSettings, undefined, 'Unable to load server settings');
}

export function saveServerSettings(update: ServerSettingsUpdate) {
  return apiRequest<ServerSettingsDocument>(routes.serverSettings, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(update)
  }, 'Unable to save server settings');
}

export function acceptMinecraftEULA() {
  return apiRequest<{ message: string }>(routes.acceptEula, { method: 'POST' }, 'Unable to accept the Minecraft EULA');
}
