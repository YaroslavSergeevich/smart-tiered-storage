export type Profile = {
  user_id: string;
  login: string;
  display_name: string | null;
  role: 'user' | 'admin';
  registered_at: string;
};

export type RequestOptions = {
  method?: 'GET' | 'POST' | 'PATCH';
  body?: Record<string, string>;
  signal?: AbortSignal;
};

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.status = status;
    this.code = code;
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
  if (!response.ok) {
    const error = payload?.error;
    throw new ApiError(
      response.status,
      typeof error?.code === 'string' ? error.code : '',
      typeof error?.message === 'string' ? error.message : 'Сервер не выполнил запрос. Повторите попытку.',
    );
  }
  if (response.status === 204) return payload;
  if (!payload || !('data' in Object(payload))) throw new Error('Сервер вернул неожиданный ответ.');
  return payload.data;
}
