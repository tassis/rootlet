interface APIErrorBody {
  detail?: string;
  message?: string;
}

export async function apiRequest<T>(path: string, init: RequestInit | undefined, fallbackError: string): Promise<T> {
  const response = await fetch(path, init);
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
