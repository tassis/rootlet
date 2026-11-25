/** @typedef {'hidden' | 'prompt' | 'detected' | 'guided'} OnboardingPhase */
/** @typedef {'start-guided' | 'back-to-detected' | 'dismiss' | 'complete'} OnboardingEvent */

/**
 * Resolve the one-time entry state for a mounted onboarding flow.
 *
 * @param {{
 *   restart: boolean;
 *   loading: boolean;
 *   runtimeStatus: string;
 *   initializationState: string;
 *   manifestExists: boolean;
 *   manifestInspectError: string | undefined;
 * }} input
 * @returns {OnboardingPhase}
 */
export function onboardingEntryPhase(input) {
  if (input.loading || input.runtimeStatus !== 'offline') return 'hidden';
  const manifestDetected = input.manifestExists || Boolean(input.manifestInspectError);
  if (input.restart) return manifestDetected ? 'detected' : 'guided';
  if (manifestDetected && input.initializationState === 'manifest-detected') return 'detected';
  if (!input.manifestExists && input.initializationState === 'empty') return 'prompt';
  return 'hidden';
}

/**
 * @param {OnboardingPhase} phase
 * @param {OnboardingEvent} event
 * @returns {OnboardingPhase}
 */
export function transitionOnboarding(phase, event) {
  switch (event) {
    case 'start-guided':
      return phase === 'prompt' || phase === 'detected' ? 'guided' : phase;
    case 'back-to-detected':
      return phase === 'guided' ? 'detected' : phase;
    case 'dismiss':
    case 'complete':
      return 'hidden';
    default:
      return phase;
  }
}
