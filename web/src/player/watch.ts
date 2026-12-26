import { retryDelay } from '../api'
import type { SessionEvent } from './scheduler'

type Source = 'latest' | 'following' | 'detail'
type Sample = {
  session_id: string
  source: Source
  video_id: string
  started_ms: number
  observed_ms: number
  seq: number
  position_ms: number
  watched_ms: number
  first_frame_ms: number | null
  completions: number
  replays: number
  finished: boolean
}

// Batches never cross an authentication boundary. Replacing a pending sample
// with a later snapshot preserves every cumulative counter.
export class Reporter {
  private pending = new Map<string, Sample>()
  private timer?: number
  private end?: () => void
  private readonly token: string
  private readonly source: Source
  constructor(token: string, source: Source) {
    this.token = token
    this.source = source
  }
  event = (e: SessionEvent) => {
    if (e.type === 'activate') this.start(e.element, e.video, e.session)
    if (e.type === 'leave') this.finish()
  }
  start(v: HTMLVideoElement, id: string, session = crypto.randomUUID() as string) {
    this.finish()
    this.end = track(v, id, session, this.source, this.enqueue)
  }
  private finish() {
    this.end?.()
    this.end = undefined
  }
  private enqueue = (sample: Sample, urgent = false) => {
    this.pending.set(sample.session_id, sample)
    if (urgent || this.pending.size >= 16) this.flush()
    else if (this.timer === undefined) this.timer = window.setTimeout(() => this.flush(), 1200)
  }
  private flush() {
    clearTimeout(this.timer)
    this.timer = undefined
    if (!this.pending.size) return
    const body = JSON.stringify({ samples: Array.from(this.pending.values()) })
    this.pending.clear()
    const send = () =>
      fetch('/api/v1/playback/events', {
        method: 'POST',
        keepalive: true,
        signal: AbortSignal.timeout(5000),
        headers: {
          'Content-Type': 'application/json',
          ...(this.token ? { Authorization: 'Bearer ' + this.token } : {}),
        },
        body,
      })
    // Retry the identical sequence once. Reporting failure never pauses playback.
    void send().then(
      (res) => {
        if (res.status >= 500 || res.status === 429)
          window.setTimeout(() => void send().catch(() => {}), retryDelay(res) || 500)
      },
      () => window.setTimeout(() => void send().catch(() => {}), 500),
    )
  }
  destroy() {
    this.finish()
    this.flush()
  }
}

function track(
  v: HTMLVideoElement,
  id: string,
  session: string,
  source: Source,
  queue: (sample: Sample, urgent?: boolean) => void,
) {
  const controller = new AbortController()
  const { signal } = controller
  const origin = performance.now()
  const now = Date.now()
  const s: Sample = {
    session_id: session,
    video_id: id,
    source,
    started_ms: now,
    observed_ms: now,
    seq: 0,
    position_ms: 0,
    watched_ms: 0,
    first_frame_ms: null,
    completions: 0,
    replays: 0,
    finished: false,
  }
  let tick = origin,
    position = v.currentTime,
    watching = false,
    total = 0,
    reported = 0
  let visible = !document.hidden,
    ended = false,
    frame: number | undefined
  const sample = () => {
    const t = performance.now()
    const dt = t - tick,
      advance = v.currentTime - position
    // A seek can jump the media clock; a stalled decoder cannot earn time.
    if (
      watching &&
      visible &&
      !v.seeking &&
      advance > 0 &&
      dt <= 1500 &&
      advance <= (dt * v.playbackRate) / 1000 + 0.25
    ) {
      total += Math.min(dt, (advance * 1000) / v.playbackRate)
    }
    position = v.currentTime
    tick = t
    if (v.readyState > 0) s.position_ms = Math.max(0, Math.round(position * 1000))
    s.watched_ms = Math.floor(total)
  }
  function publish(urgent = false) {
    if (!visible && s.seq === 0) return
    s.observed_ms = now + Math.floor(performance.now() - origin)
    s.seq++
    reported = s.watched_ms
    queue({ ...s }, urgent)
  }
  const stop = () => {
    sample()
    watching = false
    if (frame !== undefined) v.cancelVideoFrameCallback(frame)
    frame = undefined
  }
  const started = () => {
    frame = undefined
    if (signal.aborted || v.paused || v.seeking || document.hidden) return
    if (ended) {
      s.replays++
      ended = false
    }
    if (s.first_frame_ms === null) s.first_frame_ms = Math.floor(performance.now() - origin)
    sample()
    watching = true
    publish()
  }
  const play = () => {
    if (document.hidden || v.paused || v.seeking) return
    if (s.first_frame_ms === null && typeof v.requestVideoFrameCallback === 'function') {
      if (frame === undefined) frame = v.requestVideoFrameCallback(started)
    } else started()
  }
  const background = () => {
    stop()
    if (visible) publish(true)
    visible = false
  }
  v.addEventListener('playing', play, { signal })
  v.addEventListener(
    'pause',
    () => {
      stop()
      publish()
    },
    { signal },
  )
  v.addEventListener('waiting', stop, { signal })
  v.addEventListener('emptied', stop, { signal })
  v.addEventListener('seeking', stop, { signal })
  v.addEventListener(
    'seeked',
    () => {
      sample()
      if (!v.paused && v.readyState >= 3) play()
      else publish()
    },
    { signal },
  )
  v.addEventListener('ratechange', sample, { signal })
  v.addEventListener(
    'ended',
    () => {
      stop()
      if (!visible || s.first_frame_ms === null || ended) return
      ended = true
      s.completions++
      publish()
    },
    { signal },
  )
  document.addEventListener(
    'visibilitychange',
    () => {
      if (document.hidden) background()
      else {
        visible = true
        publish()
        if (!v.paused && v.readyState >= 3) play()
      }
    },
    { signal },
  )
  window.addEventListener('pagehide', background, { signal })
  if (visible) publish()
  const timer = window.setInterval(() => {
    if (!watching) return
    sample()
    const threshold = Math.min(2000, Math.ceil(v.duration * 800))
    if (s.watched_ms - reported >= 5000 || (reported < threshold && s.watched_ms >= threshold)) publish()
  }, 200)
  return () => {
    clearInterval(timer)
    controller.abort()
    stop()
    s.finished = true
    if (s.seq > 0) publish()
  }
}
