import { ApiError, INVALID_SESSION, request, describe } from '../api'

type Grant = { video_id: string; url: string; expires_at: string }
export type Playable = { id: string; playback?: Grant }
type Slot = {
  el: HTMLVideoElement
  id?: string
  version: number
  deadline: number
  retry: boolean
  started: number
}
export type Status = {
  id: string
  phase: 'loading' | 'playing' | 'paused' | 'blocked' | 'error'
  message?: string
}
type EventName = 'activate' | 'leave' | 'first_frame' | 'pause' | 'resume' | 'seek' | 'buffer' | 'replay'
export type SessionEvent = {
  element: HTMLVideoElement
  session: string
  video: string
  type: EventName
  position: number
  at: number
}
type Connection = { saveData?: boolean; effectiveType?: string }

function slot(): Slot {
  const el = document.createElement('video')
  el.playsInline = true
  el.loop = false
  el.muted = true
  el.preload = 'auto'
  return { el, version: 0, deadline: 0, retry: false, started: 0 }
}

// The scheduler is the only owner of playback intent. A slot may outlive
// multiple videos, but a request must still own both its binding and its turn.
export class Scheduler {
  private slots = [slot(), slot(), slot()]
  private current?: Slot
  private session = ''
  private previous = ''
  private paused = false
  private moving = false
  private panelOpen = false
  private get hidden() {
    return document.hidden || this.panelOpen
  }
  panel(open: boolean) {
    if (this.destroyed) return
    this.panelOpen = open
    this.visibility()
  }
  private muted = true
  private timer?: number
  private load?: AbortController
  private next?: Playable
  private slowUntil = 0
  private seenFrame = false
  private grants = new Map<string, Grant>()
  private positions = new Map<string, number>()
  private destroyed = false
  private lastTime = 0
  private readonly root: HTMLElement
  private readonly token: string
  private readonly notify: (status: Status) => void
  private readonly expire: (message: string) => void
  private readonly emit: (event: SessionEvent) => void
  constructor(
    root: HTMLElement,
    token: string,
    notify: (status: Status) => void,
    expire: (message: string) => void,
    emit: (event: SessionEvent) => void = () => {},
  ) {
    this.root = root
    this.token = token
    this.notify = notify
    this.expire = expire
    this.emit = emit
    document.addEventListener('visibilitychange', this.visibility)
  }
  private event(type: EventName) {
    const s = this.current
    if (s?.id)
      this.emit({
        element: s.el,
        session: this.session,
        video: s.id,
        type,
        position: s.el.currentTime,
        at: performance.now(),
      })
  }
  private status(phase: Status['phase'], message?: string) {
    if (!this.destroyed && this.current?.id) this.notify({ id: this.current.id, phase, message })
  }
  private get weak() {
    const net = (navigator as Navigator & { connection?: Connection }).connection
    return (
      net?.saveData ||
      ['slow-2g', '2g'].includes(net?.effectiveType || '') ||
      performance.now() < this.slowUntil
    )
  }
  private owns(s: Slot, version: number) {
    return !this.destroyed && s.version === version && this.current === s
  }
  private remember(s: Slot) {
    if (!s.id || s.el.readyState === 0) return
    this.positions.delete(s.id)
    this.positions.set(s.id, s.el.currentTime)
    if (this.positions.size > 120) this.positions.delete(this.positions.keys().next().value!)
  }
  private release(s: Slot) {
    this.remember(s)
    s.version++
    s.id = undefined
    s.deadline = 0
    s.retry = false
    const v = s.el
    v.onended = v.onwaiting = v.onplaying = v.onloadedmetadata = v.onerror = v.ontimeupdate = null
    v.pause()
    v.removeAttribute('src')
    v.load()
    v.remove()
  }
  private stop() {
    window.clearTimeout(this.timer)
    this.load?.abort()
    this.load = undefined
    if (this.current) {
      this.current.el.pause()
      this.current.el.playbackRate = 1
    }
  }
  private visibility = () => {
    if (this.hidden) {
      this.stop()
      for (const s of this.slots) if (s !== this.current && s.id) this.release(s)
    } else this.resume()
  }
  suspend() {
    this.moving = true
    this.stop()
    for (const s of this.slots)
      if (s !== this.current && s.id && s.id !== this.next?.id && s.id !== this.previous) this.release(s)
  }
  setMuted(muted: boolean) {
    this.muted = muted
    if (this.current) this.current.el.muted = muted
  }
  toggle() {
    if (!this.current) return
    if (this.paused || this.current.el.paused) {
      this.paused = false
      this.event('resume')
      this.resume()
    } else {
      this.paused = true
      this.current.el.pause()
      this.status('paused')
      this.event('pause')
    }
  }
  rate(rate: number) {
    if (this.current) this.current.el.playbackRate = rate
  }
  seek(value: number) {
    const v = this.current?.el
    if (v && Number.isFinite(v.duration)) {
      v.currentTime = Math.min(v.duration, Math.max(0, value))
      this.event('seek')
    }
  }
  get time() {
    return this.current?.el.currentTime || 0
  }
  private usable(g?: Grant) {
    return !!g && Date.parse(g.expires_at) > Date.now() + 1500
  }
  private async authorize(s: Slot, item: Playable, force = false) {
    if (this.hidden || this.moving) return
    const version = s.version
    const cached = this.grants.get(item.id)
    let grant: Grant | undefined
    if (!force) grant = this.usable(cached) ? cached : item.playback
    if (!this.usable(grant)) {
      this.load?.abort()
      const controller = new AbortController()
      this.load = controller
      const ids = [item.id]
      if (s === this.current && this.next && !this.weak) ids.push(this.next.id)
      try {
        const result = await request<{ items: Grant[] }>(
          '/playback/grants',
          'POST',
          { video_ids: ids },
          this.token,
          controller.signal,
        )
        if (controller.signal.aborted || s.version !== version || this.destroyed) return
        this.grants.clear()
        for (const g of result.items) this.grants.set(g.video_id, g)
        grant = this.grants.get(item.id)
        if (!grant) throw new ApiError(10005, '作品已不可用。', null)
      } catch (e) {
        if (controller.signal.aborted || s.version !== version || this.destroyed) return
        if (e instanceof ApiError && e.code === INVALID_SESSION) this.expire(e.message)
        else if (this.current === s) this.status('error', describe(e))
        return
      }
    }
    if (!grant || this.destroyed || s.version !== version || this.hidden || this.moving) return
    s.deadline = Date.parse(grant.expires_at)
    const el = s.el
    el.onloadedmetadata = () => {
      if (s.version !== version) return
      const t = this.positions.get(item.id) || 0
      if (t > 0 && t < el.duration - 0.1) el.currentTime = t
    }
    el.onplaying = () => {
      if (!this.owns(s, version) || this.hidden || this.moving || this.paused) {
        el.pause()
        return
      }
      s.retry = false
      this.status('playing')
      if (!this.seenFrame) {
        this.seenFrame = true
        if (performance.now() - s.started > 400) this.slowUntil = performance.now() + 10000
        if (el.requestVideoFrameCallback)
          el.requestVideoFrameCallback(() => {
            if (this.owns(s, version)) this.event('first_frame')
          })
        else this.event('first_frame')
      }
      this.prefetch()
    }
    el.onwaiting = () => {
      if (!this.owns(s, version) || this.moving || this.hidden || this.paused) return
      this.status('loading')
      if (this.seenFrame) {
        this.event('buffer')
        this.slowUntil = performance.now() + 10000
        for (const other of this.slots) if (other !== s && other.id) this.release(other)
      }
    }
    el.onended = () => {
      if (!this.owns(s, version) || this.paused || this.moving || this.hidden) return
      // Let the analytics listener observe the completed pass before looping.
      queueMicrotask(() => {
        if (this.owns(s, version) && el.ended) this.resume()
      })
    }
    el.ontimeupdate = () => {
      if (!this.owns(s, version)) return
      if (el.duration && this.lastTime > el.duration - 0.5 && el.currentTime < 0.5) this.event('replay')
      this.lastTime = el.currentTime
    }
    el.onerror = () => {
      if (s.version !== version) return
      if (s !== this.current) {
        this.release(s)
        return
      }
      if (!s.retry && Date.now() >= s.deadline - 3000 && !this.hidden && !this.moving) this.reload(true)
      else this.status('error', '无法继续播放，请重试。')
    }
    el.src = grant.url
    if (s === this.current) this.play(s)
  }
  private play(s: Slot) {
    if (this.hidden || this.moving || this.destroyed || this.current !== s) return
    if (this.paused) {
      this.status('paused')
      return
    }
    const version = s.version
    s.el.muted = this.muted
    void s.el.play().catch((err) => {
      if (
        !this.owns(s, version) ||
        this.moving ||
        this.hidden ||
        this.paused ||
        err.name === 'AbortError'
      )
        return
      if (err.name === 'NotAllowedError') this.status('blocked')
      else if (!s.el.error) this.status('error', '视频暂时无法播放。')
    })
  }
  private bind(item: Playable, active: boolean) {
    const mount = this.root.querySelector<HTMLElement>('[data-slot="' + item.id + '"]')
    if (!mount) return
    let s = this.slots.find((x) => x.id === item.id)
    if (!s)
      s =
        this.slots.find((x) => !x.id) ||
        this.slots.find((x) => x !== this.current && x.id !== this.previous)!
    if (s.id !== item.id) {
      if (s.id) this.release(s)
      s.id = item.id
      s.version++
      s.started = performance.now()
    }
    if (s.el.parentElement !== mount) mount.append(s.el)
    if (active) {
      this.current = s
      s.started = performance.now()
    }
    if (!s.el.hasAttribute('src')) void this.authorize(s, item)
    else if (active) this.resume()
  }
  private resume() {
    const s = this.current
    if (!s?.id || this.hidden || this.moving || this.destroyed) return
    if (!s.el.hasAttribute('src') || s.el.error || s.deadline <= Date.now()) this.reload()
    else this.play(s)
  }
  reload(retry = false) {
    const s = this.current
    if (!s?.id) return
    const id = s.id
    this.stop()
    this.release(s)
    s.id = id
    s.started = performance.now()
    s.retry = retry
    this.root.querySelector<HTMLElement>('[data-slot="' + id + '"]')?.append(s.el)
    this.status('loading')
    void this.authorize(s, { id }, true)
  }
  private prefetch() {
    window.clearTimeout(this.timer)
    if (this.weak) {
      for (const other of this.slots) if (other !== this.current && other.id) this.release(other)
      return
    }
    this.timer = window.setTimeout(() => {
      const next = this.next
      if (
        !next ||
        this.moving ||
        this.hidden ||
        this.destroyed ||
        this.weak ||
        this.paused ||
        !this.current ||
        this.current.el.paused
      )
        return
      this.bind(next, false)
    }, 100)
  }
  reset() {
    this.stop()
    this.event('leave')
    for (const s of this.slots) if (s.id) this.release(s)
    this.current = undefined
    this.grants.clear()
  }
  activate(item: Playable, next?: Playable, restore = 0) {
    if (restore > 0) this.positions.set(item.id, restore)
    if (this.destroyed) return
    this.moving = false
    this.next = next
    if (this.current?.id === item.id) {
      // A fast swipe can unmount and remount the same virtual slide.
      const host = this.root.querySelector<HTMLElement>('[data-slot="' + item.id + '"]')
      if (host && this.current.el.parentElement !== host) host.append(this.current.el)
      if (this.current.el.paused) this.resume()
      else this.prefetch()
      return
    }
    this.stop()
    if (this.current) {
      this.event('leave')
      this.remember(this.current)
      this.previous = this.current.id || ''
    }
    this.paused = false
    this.seenFrame = false
    this.lastTime = 0
    this.session = crypto.randomUUID()
    for (const s of this.slots) {
      if (s.id && s.id !== item.id && (this.weak || (s.id !== this.previous && s.id !== next?.id)))
        this.release(s)
    }
    this.notify({ id: item.id, phase: 'loading' })
    this.bind(item, true)
    this.event('activate')
  }
  destroy() {
    this.event('leave')
    this.destroyed = true
    this.stop()
    document.removeEventListener('visibilitychange', this.visibility)
    for (const s of this.slots) this.release(s)
    this.current = undefined
    this.grants.clear()
    this.positions.clear()
  }
}
