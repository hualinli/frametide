import { useEffect, useRef, useState } from 'react'
import { request, describe } from './api'

type Grant = { url: string; expires_at: string }

export default function Player({
  id,
  token,
  poster,
  muted = false,
  loop = false,
}: {
  id: string
  token: string
  poster?: string
  muted?: boolean
  loop?: boolean
}) {
  const ref = useRef<HTMLVideoElement>(null)
  const [error, setError] = useState('')
  const [retry, setRetry] = useState(0)
  useEffect(() => {
    const el = ref.current!
    const controller = new AbortController()
    let expires = 0
    let busy = false
    let playing = true
    let position = 0
    let recovered = false
    async function load() {
      if (busy || controller.signal.aborted) return
      busy = true
      setError('')
      try {
        const grant = await request<Grant>(
          '/videos/' + id + '/playback',
          'POST',
          undefined,
          token,
          controller.signal,
        )
        if (controller.signal.aborted) return
        expires = Date.parse(grant.expires_at)
        el.src = grant.url
      } catch (e) {
        if (!controller.signal.aborted) setError(describe(e))
      } finally {
        busy = false
      }
    }
    el.onplay = () => {
      playing = true
    }
    el.onpause = () => {
      if (!el.error) playing = false
    }
    el.ontimeupdate = () => {
      if (!el.error && el.readyState >= 1) position = el.currentTime
    }
    el.onloadedmetadata = () => {
      if (position > 0) el.currentTime = position
      if (playing) void el.play().catch(() => {})
    }
    el.onplaying = () => {
      recovered = false
    }
    el.onerror = () => {
      if (!recovered && Date.now() >= expires - 3000) {
        recovered = true
        position = el.currentTime || position
        void load()
      } else setError('无法继续播放，请检查网络或视频格式。')
    }
    void load()
    return () => {
      controller.abort()
      el.onplaying = el.onerror = el.onloadedmetadata = el.ontimeupdate = el.onplay = el.onpause = null
      el.pause()
      el.removeAttribute('src')
      el.load()
    }
  }, [id, token, retry])
  return (
    <div className="screen">
      <video ref={ref} controls playsInline muted={muted} loop={loop} poster={poster} />
      {error && (
        <div role="alert">
          {error} <button onClick={() => setRetry(retry + 1)}>重新加载</button>
        </div>
      )}
    </div>
  )
}
