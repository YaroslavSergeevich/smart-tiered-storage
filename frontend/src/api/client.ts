export type Profile = {
  user_id: string;
  login: string;
  display_name: string | null;
  role: 'user' | 'admin';
  registered_at: string;
};

export type RequestOptions = {
  method?: 'GET' | 'POST' | 'PATCH' | 'PUT' | 'DELETE';
  body?: Record<string, unknown>;
  signal?: AbortSignal;
};

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly conflicts?: unknown;

  constructor(status: number, code: string, message: string, conflicts?: unknown) {
    super(message);
    this.status = status;
    this.code = code;
    this.conflicts = conflicts;
  }
}

export async function request<T>(path: `/${string}`, { method, body, signal }: RequestOptions = {}): Promise<T> {
  let response: Response;
  try {
    response = await fetch(`/api/v1${path}`, {
      method, signal, credentials: 'same-origin',
      headers: body && { 'Content-Type': 'application/json' },
      body: body && JSON.stringify(body),
    });
  } catch (error) {
    if (signal?.aborted) throw error;
    throw new Error('Не удалось связаться с сервером. Повторите попытку.');
  }

  const payload = response.status === 204 ? undefined : await response.json().catch(() => undefined);
  return responseData<T>(response.status, payload);
}

export function responseData<T>(status: number, payload: unknown): T {
  const envelope = payload as { data?: T; error?: { code?: unknown; message?: unknown; conflicts?: unknown } } | undefined;
  if (status < 200 || status >= 300) {
    const error = envelope?.error;
    throw new ApiError(
      status,
      typeof error?.code === 'string' ? error.code : '',
      typeof error?.message === 'string' ? error.message : 'Сервер не выполнил запрос. Повторите попытку.',
      error?.conflicts,
    );
  }
  if (status === 204) return undefined as T;
  if (!payload || !('data' in Object(payload))) throw new Error('Сервер вернул неожиданный ответ.');
  return envelope!.data as T;
}
