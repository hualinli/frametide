export type User = { id: string; username: string }
export type Credentials = { username: string; password: string }

export const INVALID_SESSION = 11006

type Envelope<T> = { code: number; message: string; data: T }

// The API sends whole seconds. Add jitter after the minimum delay.
export function retryDelay(res: Response): number {
  const seconds = Number(res.headers.get('Retry-After'))
  if (Number.isSafeInteger(seconds) && seconds > 0 && seconds <= 86400)
    return seconds * 1000 + Math.floor(Math.random() * 250)
  return res.status === 429 || res.status === 503 ? 1000 : 0
}

export class ApiError extends Error {
  constructor(
    public code: number,
    message: string,
    public requestId: string | null,
    public retryMs = 0,
  ) {
    super(message)
  }
}

export async function request<T>(
  path: string,
  method: 'PUT' | 'POST' | 'GET' | 'PATCH' | 'DELETE',
  data?: object,
  token?: string,
  signal?: AbortSignal,
  operation?: string,
): Promise<T> {
  const headers = new Headers()
  if (operation) headers.set('Idempotency-Key', operation)
  if (token) headers.set('Authorization', 'Bearer ' + token)
  if (data)
    headers.set('Content-Type', data instanceof Blob ? 'application/octet-stream' : 'application/json')

  const timeout = AbortSignal.timeout(10000)
  const res = await fetch('/api/v1' + path, {
    method,
    headers,
    body: data instanceof Blob ? data : data ? JSON.stringify(data) : undefined,
    signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
  })
  const requestId = res.headers.get('X-Request-ID')
  const body: Envelope<T> | null = await res.json().catch(() => null)
  if (!body || !Number.isInteger(body.code) || typeof body.message !== 'string' || !('data' in body)) {
    throw new ApiError(10004, '服务暂时不可用，请稍后重试。', requestId, retryDelay(res))
  }
  if (!res.ok || body.code !== 0) {
    throw new ApiError(body.code, body.message, requestId, retryDelay(res))
  }
  return body.data
}

export const api = {
  register: (data: Credentials) => request<{ user: User }>('/auth/register', 'POST', data),
  login: (data: Credentials) => request<{ user: User; token: string }>('/auth/login', 'POST', data),
  me: (token: string, signal: AbortSignal) =>
    request<{ user: User }>('/users/me', 'GET', undefined, token, signal),
  rename: (token: string, username: string) =>
    request<{ user: User }>('/users/me/username', 'PATCH', { username }, token),
  logout: (token: string) => request<null>('/auth/logout', 'POST', undefined, token),
}

export function describe(error: unknown) {
  return error instanceof ApiError ? error.message : '无法连接服务器，请检查网络后重试。'
}
