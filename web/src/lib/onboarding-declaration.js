/** @param {string} value */
function tomlString(value) {
  return JSON.stringify(value);
}

/** @param {string[]} values */
function tomlArray(values) {
  return `[${values.map(tomlString).join(',')}]`;
}

/** @param {'stdin' | 'terminate' | 'kill'} method @param {string} command @param {number} timeoutSeconds */
function stopDeclaration(method, command, timeoutSeconds) {
  if (method === 'kill') return '[process.stop]\nmethod="kill"\n';
  const commandLine = method === 'stdin' ? `command=${tomlString(command)}\n` : '';
  return `[process.stop]\nmethod=${tomlString(method)}\n${commandLine}timeout_seconds=${timeoutSeconds}\n`;
}

/**
 * Build the canonical bootstrap declaration for one onboarding launch choice.
 * The backend remains responsible for full schema and path validation.
 * @param {{
 *   method: 'managed' | 'existing-jar' | 'script' | 'exec',
 *   name: string,
 *   version: string,
 *   platform: 'vanilla' | 'fabric' | 'neoforge' | 'forge',
 *   platformVersion: string,
 *   initialHeap: string,
 *   maximumHeap: string,
 *   javaMajor: number,
 *   jar: string,
 *   scriptUnix: string,
 *   scriptWindows: string,
 *   execCommand: string,
 *   args: string[],
 *   stopMethod: 'stdin' | 'terminate' | 'kill',
 *   stopCommand: string,
 *   stopTimeoutSeconds: number
 * }} input
 */
export function generatedOnboardingDeclaration(input) {
  const identity = `schema_version=1\nname=${tomlString(input.name)}\n`;
  if (input.method === 'managed') {
    const platformVersion = input.platform === 'vanilla' ? '' : `platform_version=${tomlString(input.platformVersion)}\n`;
    return `${identity}kind="minecraft-java"\n[setup]\nmode="managed"\n[minecraft]\nversion=${tomlString(input.version)}\nplatform=${tomlString(input.platform)}\n${platformVersion}[process.java]\ninitial_heap=${tomlString(input.initialHeap)}\nmaximum_heap=${tomlString(input.maximumHeap)}\njvm_args=[]\nargs=["nogui"]\n`;
  }
  if (input.method === 'existing-jar') {
    return `${identity}kind="minecraft-java"\n[setup]\nmode="external"\n[minecraft]\nplatform=${tomlString(input.platform)}\n[process.java]\nmode="jar"\nminimum_version=${input.javaMajor}\ninitial_heap=${tomlString(input.initialHeap)}\nmaximum_heap=${tomlString(input.maximumHeap)}\njar=${tomlString(input.jar)}\njvm_args=[]\nargs=["nogui"]\n`;
  }
  if (input.method === 'script') {
    const unix = input.scriptUnix ? `unix=${tomlString(input.scriptUnix)}\n` : '';
    const windows = input.scriptWindows ? `windows=${tomlString(input.scriptWindows)}\n` : '';
    return `${identity}kind="generic-server"\n[setup]\nmode="external"\n[process.script]\n${unix}${windows}args=${tomlArray(input.args)}\n${stopDeclaration(input.stopMethod, input.stopCommand, input.stopTimeoutSeconds)}`;
  }
  return `${identity}kind="generic-server"\n[setup]\nmode="external"\n[process.exec]\ncommand=${tomlString(input.execCommand)}\nargs=${tomlArray(input.args)}\n${stopDeclaration(input.stopMethod, input.stopCommand, input.stopTimeoutSeconds)}`;
}
