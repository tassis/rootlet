import type {
  Diagnostic,
  Instance,
  InstanceDefinition,
  InstanceLocalState,
  LogBatch,
  PreparationProgress,
  ReadinessCheck,
  Runtime
} from '#lib/rootlet.ts';
import { apiRequest } from '#lib/api/client.ts';
import type { APIRequestOptions } from '#lib/api/client.ts';
import type { OnboardingDescription, OnboardingDraft, ProviderDescriptor } from '#lib/onboarding.ts';

export interface InstanceConfigurationDocument {
  writeSourceEpoch?: string | null;
  identityLocked: boolean;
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
  providers: '/api/v1/providers',
  describe: '/api/v1/onboarding/describe',
  runtime: '/api/v1/instance/runtime',
  preparation: '/api/v1/instance/preparation',
  events: '/api/v1/events',
  prepare: '/api/v1/instance/prepare',
  logs: (after: number) => `/api/v1/instance/logs?${new URLSearchParams({ after: String(after) })}`,
  logsSnapshot: '/api/v1/instance/logs?snapshot=true',
  action: (action: 'start' | 'stop') => `/api/v1/instance/${action}`,
  command: '/api/v1/instance/command',
  serverSettings: '/api/v1/instance/provider',
  providerActions: '/api/v1/instance/actions'
};

export const liveEventsURL = routes.events;

export function getInstance(inspectManifest = false, options?: APIRequestOptions) {
  const target = inspectManifest ? `${routes.instance}?${new URLSearchParams({ inspectManifest: 'true' })}` : routes.instance;
  return apiRequest<APIInstance>(target, undefined, 'Instance request failed', options).then((instance): Instance => ({
    ...instance,
    readiness: instance.readiness.map((check): ReadinessCheck => ({
      ...check,
      action: check.action === 'bootstrap' ? 'initialize' : check.action
    }))
  }));
}

export function getInstanceConfiguration(options?: APIRequestOptions) {
  return apiRequest<InstanceConfigurationDocument>(routes.instanceConfiguration, undefined, 'Unable to load instance configuration', options);
}

export function saveInstanceConfiguration(update: InstanceConfigurationUpdate) {
  let writeSourceEpoch: string | null = null;
  return apiRequest<InstanceConfigurationDocument>(routes.instanceConfiguration, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(update)
  }, 'Unable to save instance configuration', { metadataObserver: response => { writeSourceEpoch = response.headers.get('X-Rootlet-Epoch'); } })
    .then(saved => ({ ...saved, writeSourceEpoch }));
}

export type InstanceImportRequest = { source: 'root' } | { source: 'upload'; content: string };
export interface InstanceImportPreview {
  source: 'root' | 'upload';
  definition: InstanceDefinition;
  manifestRevision: string | null;
}
export type InstanceBootstrapRequest = { source: 'root'; javaRuntime?: string } | { source: 'upload'; content: string; javaRuntime?: string } | { source: 'guided'; draft: OnboardingDraft } | { source: 'root'; draft: OnboardingDraft; manifestRevision: string } | { source: 'upload'; draft: OnboardingDraft };

export function previewInstanceImport(request: InstanceImportRequest) {
  return apiRequest<InstanceImportPreview>('/api/v1/onboarding/import', {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(request)
  }, 'Unable to read the imported declaration');
}

export interface BootstrapConfirmation {
  writeSourceEpoch?: string | null;
  configuration: InstanceConfigurationDocument;
  // Recovery can confirm authority even when readiness cannot yet be refreshed.
  readiness: ReadinessCheck[] | null;
}

export function bootstrapInstance(request: InstanceBootstrapRequest) {
  let writeSourceEpoch: string | null = null;
  return apiRequest<BootstrapConfirmation>(routes.instanceBootstrap, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(request)
  }, 'Unable to initialize the instance', { metadataObserver: response => { writeSourceEpoch = response.headers.get('X-Rootlet-Epoch'); } })
    .then(saved => ({ ...saved, writeSourceEpoch }));
}

export function saveInstanceDraft(revision: string, draft: OnboardingDraft) {
  let writeSourceEpoch: string | null = null;
  return apiRequest<BootstrapConfirmation>('/api/v1/instance/draft', {
    method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ revision, draft })
  }, 'Unable to save the unused Instance configuration', { metadataObserver: response => { writeSourceEpoch = response.headers.get('X-Rootlet-Epoch'); } })
    .then(saved => ({ ...saved, writeSourceEpoch }));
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

export function getProviders() {
  return apiRequest<{ providers: ProviderDescriptor[] }>(routes.providers, undefined, 'Unable to load supported providers');
}

export function describeOnboarding(draft: OnboardingDraft, declaration = false) {
  return apiRequest<OnboardingDescription>(`${routes.describe}${declaration ? '?declaration=true' : ''}`, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(draft)
  }, 'Unable to validate onboarding parameters');
}

export function getRuntime(options?: APIRequestOptions) {
  return apiRequest<Runtime>(routes.runtime, undefined, 'Runtime request failed', options);
}

export function getPreparation(options?: APIRequestOptions) {
  return apiRequest<{ preparation: PreparationProgress | null }>(routes.preparation, undefined, 'Preparation progress request failed', options);
}

export function getServerLogs(after: number, options?: APIRequestOptions) {
  return apiRequest<LogBatch>(routes.logs(after), undefined, 'Log request failed', options);
}

export function getServerLogSnapshot(options?: APIRequestOptions) {
  return apiRequest<LogBatch>(routes.logsSnapshot, undefined, 'Log snapshot request failed', options);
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

export function getProviderSettings<T>() {
  return apiRequest<T>(routes.serverSettings, undefined, 'Unable to load provider settings');
}

export function saveProviderSettings<T>(update: unknown) {
  return apiRequest<T>(routes.serverSettings, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(update)
  }, 'Unable to save provider settings');
}

export function invokeProviderAction(action: string, params?: Record<string, unknown>) {
  return apiRequest<{ message: string }>(routes.providerActions, {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ action, params })
  }, 'Unable to complete the provider action');
}
