interface APIErrorBody {
  detail?: string;
  message?: string;
}

export interface APIRequestOptions {
  metadataObserver?: (response: Response) => boolean | void;
  signal?: AbortSignal;
}

export class ObsoleteReadError extends Error {
  constructor() { super('The read no longer belongs to the active view.'); this.name = 'ObsoleteReadError'; }
}

export function isObsoleteReadError(error: unknown): error is ObsoleteReadError {
  return error instanceof ObsoleteReadError;
}

export async function apiRequest<T>(path: string, init: RequestInit | undefined, fallbackError: string, options?: APIRequestOptions): Promise<T> {
  const response = await fetch(path, options?.signal ? { ...init, signal: options.signal } : init);
  try {
    if (options?.metadataObserver?.(response) === false) throw new ObsoleteReadError();
  } catch (error) {
    void response.body?.cancel().catch(() => {});
    throw error;
  }
  if (!response.ok) {
    let body: APIErrorBody = {};
    try {
      body = await response.json();
    } catch {
      // The status code remains useful when a proxy returns a non-JSON error.
    }
    throw new Error(body.detail ?? body.message ?? `${fallbackError} (${response.status})`);
  }
  return response.json() as Promise<T>;
}
