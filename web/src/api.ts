export type User = { id: string; username: string }
export type Credentials = { username: string; password: string }

const messages: Record<string, string> = {
  invalid_username: '用户名需为 1–32 个字母、数字或下划线，支持中文。',
  invalid_password: '密码需为 8–128 个字符，不能全是空白。',
  username_taken: '这个用户名已被使用，请换一个。',
  missing_credentials: '请输入用户名和密码。',
  invalid_credentials: '用户名或密码不正确，请重试。',
  invalid_session: '登录已过期，请重新登录。',
  too_many_requests: '请求过于频繁，请稍后重试。',
  service_unavailable: '服务暂时不可用，请稍后重试。',
}

export class ApiError extends Error {
  constructor(public code: string) {
    super(messages[code] || '请求未完成，请稍后再试。')
  }
}

async function request<T>(
  path: string,
  method: 'POST' | 'GET' | 'PATCH',
  data?: object,
  token?: string,
  signal?: AbortSignal,
): Promise<T> {
  const headers = new Headers()
  if (token) headers.set('Authorization', 'Bearer ' + token)
  if (data) headers.set('Content-Type', 'application/json')

  const timeout = AbortSignal.timeout(10000)
  const res = await fetch('/api/v1' + path, {
    method, headers, body: data ? JSON.stringify(data) : undefined,
    signal: signal ? AbortSignal.any([signal, timeout]) : timeout,
  })
  if (res.status === 204) return undefined as T
  const body = await res.json().catch(() => null)
  if (!res.ok || !body) throw new ApiError(body?.error ?? 'service_unavailable')
  return body
}

export const api = {
  register: (data: Credentials) => request<{ user: User }>('/auth/register', 'POST', data),
  login: (data: Credentials) => request<{ user: User; token: string }>('/auth/login', 'POST', data),
  me: (token: string, signal: AbortSignal) => request<{ user: User }>('/users/me', 'GET', undefined, token, signal),
  rename: (token: string, username: string) =>
    request<{ user: User }>('/users/me/username', 'PATCH', { username }, token),
  logout: (token: string) => request<void>('/auth/logout', 'POST', undefined, token),
}

export function describe(error: unknown) {
  return error instanceof ApiError ? error.message : '无法连接服务器，请检查网络后重试。'
}
