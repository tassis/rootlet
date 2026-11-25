/**
 * Preserve the result of an explicit optional-manifest inspection across
 * ordinary polling refreshes. A later explicit inspection always replaces it.
 *
 * @template {{ configuration: { exists: boolean }, initialization: { manifestExists: boolean, manifestValid: boolean, manifestDiagnostics: unknown[], manifestInspectError?: string } }} T
 * @param {T} current
 * @param {T} refreshed
 * @param {boolean} inspectedManifest
 * @returns {T}
 */
export function preserveManifestInspection(current, refreshed, inspectedManifest) {
  if (!inspectedManifest && current.configuration.exists && refreshed.configuration.exists
    && (current.initialization.manifestExists || current.initialization.manifestInspectError)) {
    refreshed.initialization.manifestExists = current.initialization.manifestExists;
    refreshed.initialization.manifestValid = current.initialization.manifestValid;
    refreshed.initialization.manifestDiagnostics = current.initialization.manifestDiagnostics;
    refreshed.initialization.manifestInspectError = current.initialization.manifestInspectError;
  }
  return refreshed;
}
