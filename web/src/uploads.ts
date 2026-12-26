import { request, ApiError, retryDelay } from './api'

export type Asset = {
  id: string
  video_id?: string
  state: 'pending' | 'verifying' | 'ready' | 'failed' | 'recycling' | 'expired' | 'deleted'
  size: number
  width?: number
  height?: number
  duration_ms?: number
  version: number
  failure?: string
  created_at: string
}

type Grant = { asset: Asset; upload_url?: string; headers?: Record<string, string> }

export const uploads = {
  apply: (token: string, id: string, file: File) =>
    request<Grant>('/media/uploads', 'POST', { request_id: id, size: file.size }, token),
  list: (token: string, before?: string, signal?: AbortSignal) =>
    request<{ items: Asset[]; has_more: boolean }>(
      '/media/uploads' + (before ? '?before=' + before : ''),
      'GET',
      undefined,
      token,
      signal,
    ),
  confirm: (token: string, id: string) =>
    request<Asset>('/media/' + id + '/confirm', 'POST', undefined, token),
  cancel: (token: string, id: string) => request<null>('/media/' + id, 'DELETE', undefined, token),
  preview: (token: string, id: string) =>
    request<{ url: string }>('/media/' + id + '/preview', 'GET', undefined, token),
}

// Send just the file and the signed storage headers. Never forward the API bearer.
export function transfer(grant: Grant, file: File, signal: AbortSignal, update: (n: number) => void) {
  return new Promise<void>((resolve, reject) => {
    if (!grant.upload_url || !grant.headers || signal.aborted) return reject(new Error('上传已取消。'))
    const xhr = new XMLHttpRequest()
    xhr.open('PUT', grant.upload_url)
    for (const [key, value] of Object.entries(grant.headers)) xhr.setRequestHeader(key, value)
    const cancel = () => xhr.abort()
    signal.addEventListener('abort', cancel, { once: true })
    xhr.upload.onprogress = (e) => update(Math.floor((e.loaded * 100) / file.size))
    xhr.onloadend = () => signal.removeEventListener('abort', cancel)
    xhr.onerror = () => reject(new Error('文件传输失败，请检查网络后重试。'))
    xhr.onabort = () => reject(new Error('上传已取消。'))
    xhr.onload = () => {
      // A retry after a lost response can return 412. Confirm with the API in both cases.
      if (xhr.status === 200 || xhr.status === 412) resolve()
      else
        reject(new Error(xhr.status === 403 ? '上传链接已过期，请重新选择文件。' : '上传失败，请重试。'))
    }
    xhr.send(file)
  })
}

// Each authenticated stream starts with a snapshot. The server bounds its lifetime.
export async function watch(token: string, id: string, signal: AbortSignal, update: (a: Asset) => void) {
  const res = await fetch('/api/v1/media/' + id + '/events', {
    signal: AbortSignal.any([signal, AbortSignal.timeout(15000)]),
    headers: { Authorization: 'Bearer ' + token, Accept: 'text/event-stream' },
  })
  if (!res.ok) {
    const body = await res.json().catch(() => null)
    throw new ApiError(
      body?.code ?? 10004,
      body?.message ?? '状态连接异常',
      res.headers.get('X-Request-ID'),
      retryDelay(res),
    )
  }
  if (!res.body || !res.headers.get('content-type')?.startsWith('text/event-stream')) throw new Error()
  const reader = res.body.pipeThrough(new TextDecoderStream()).getReader()
  let buffer = ''
  try {
    while (!signal.aborted) {
      const { value, done } = await reader.read()
      if (done) break
      buffer += value
      const frames = buffer.split(/\r?\n\r?\n/)
      buffer = frames.pop()!
      for (const frame of frames) {
        const data = frame
          .split(/\r?\n/)
          .filter((l) => l.startsWith('data:'))
          .map((l) => l.slice(5))
          .join('\n')
        if (!data) continue
        const asset: Asset = JSON.parse(data)
        if (asset.id !== id) throw new Error()
        update(asset)
        if (asset.state !== 'verifying') return
      }
    }
  } finally {
    await reader.cancel().catch(() => {})
  }
}
