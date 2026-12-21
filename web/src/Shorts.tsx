import { useState, useEffect, useLayoutEffect, useRef, type PointerEvent } from 'react'
import {
  ArrowDown,
  ArrowUp,
  Grid2X2,
  LoaderCircle,
  Pause,
  Play,
  RotateCcw,
  Volume2,
  VolumeX,
  Plus,
  Heart,
  UserRound,
} from 'lucide-react'
import { request, ApiError, describe, INVALID_SESSION, type User } from './api'
import { Comments } from './Comments'
import { Controls, type Summary } from './Interactions'
import { Reporter } from './player/watch'
import { Scheduler, type Playable, type Status } from './player/scheduler'
import './shorts.css'

type Clip = Playable & {
  comment_count: number
  view_count: number
  title: string
  description: string
  duration_ms: number
  cover_url: string
  author: User & { nickname?: string; avatar_url?: string }
  relationship: { following: boolean; followed_by: boolean } | null
  interaction: Summary | null
}
type Page = { items: Clip[]; next_cursor: string }
type Props = { user: User | null; token: string; onExit: (msg: string) => void }
type Saved = { rows: Clip[]; index: number; cursor: string; time: number }
function empty(): Saved {
  return { rows: [], index: 0, cursor: '', time: 0 }
}
const stamp = (seconds: number) =>
  Math.floor(seconds / 60) + ':' + String(Math.floor(seconds) % 60).padStart(2, '0')

export default function Shorts(props: Props) {
  const [tab, setTab] = useState<'latest' | 'following'>('latest')
  const [muted, setMuted] = useState(true)
  const pages = useRef({ latest: empty(), following: empty() })
  const switchTo = (name: typeof tab) => {
    if (name === 'following' && !props.user) {
      location.hash = 'login'
      return
    }
    setTab(name)
  }
  return (
    <main className="layout dark gallery shorts">
      <header className="short-nav">
        <a href="#home" aria-label="卡片浏览">
          <img src="/mark.svg" alt="" />
          <b>FrameTide</b>
        </a>
        <nav>
          <button aria-pressed={tab === 'following'} onClick={() => switchTo('following')}>
            关注
          </button>
          <button aria-pressed={tab === 'latest'} onClick={() => switchTo('latest')}>
            最新
          </button>
        </nav>
        <div>
          <a href="#home" aria-label="切换到卡片列表" title="卡片列表">
            <Grid2X2 size={21} />
          </a>
          <a href={props.user ? '#studio' : '#login'} className="short-login">
            {props.user ? (
              <>
                <Plus size={16} />
                <b>投稿</b>
              </>
            ) : (
              '登录'
            )}
          </a>
        </div>
      </header>
      <Deck
        key={tab}
        {...props}
        tab={tab}
        saved={pages.current[tab]}
        muted={muted}
        sound={() => setMuted(!muted)}
        invalidate={() => {
          pages.current.following = empty()
        }}
      />
    </main>
  )
}

function Deck({
  user,
  token,
  onExit,
  tab,
  saved,
  muted,
  sound,
  invalidate,
}: Props & {
  tab: 'latest' | 'following'
  saved: Saved
  muted: boolean
  sound: () => void
  invalidate: () => void
}) {
  const [rows, setRows] = useState(saved.rows)
  const [index, setIndex] = useState(saved.index)
  const [center, setCenter] = useState(saved.index)
  const [cursor, setCursor] = useState(saved.cursor)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [status, setStatus] = useState<Status>({ id: '', phase: 'loading' })
  const [time, setTime] = useState(0)
  const [burst, setBurst] = useState(0)
  const [speed, setSpeed] = useState(false)
  const [pending, setPending] = useState(false)
  const [notice, setNotice] = useState('')
  const view = useRef<HTMLDivElement>(null)
  const scheduler = useRef<Scheduler | null>(null)
  const loading = useRef<AbortController | null>(null)
  const settle = useRef(0)
  const tap = useRef(0)
  const hold = useRef(0)
  const point = useRef<{ x: number; y: number; held: boolean } | null>(null)
  const offset = useRef(0)
  const attempted = useRef(false)
  const restoring = useRef(true)
  const moving = useRef(false)
  const clip = rows[index]
  const phase = status.id === clip?.id ? status.phase : 'loading'
  const total = (clip?.duration_ms || 0) / 1000
  const following = tab === 'following'
  const exhausted = !cursor && rows.length > 0
  const onError = (e: unknown, set: (s: string) => void) => {
    if (e instanceof ApiError && e.code === INVALID_SESSION) onExit(e.message)
    else set(describe(e))
  }
  async function fetchPage(reset = false) {
    if (loading.current && !reset) return
    if (reset) {
      loading.current?.abort()
      scheduler.current?.reset()
      moving.current = false
      clearTimeout(settle.current)
      setIndex(0)
      setCenter(0)
      setRows([])
      setCursor('')
      setTime(0)
      restoring.current = true
      offset.current = 0
      saved.time = 0
    }
    attempted.current = true
    const ctrl = new AbortController()
    loading.current = ctrl
    setBusy(true)
    setError('')
    try {
      let next = reset ? '' : cursor
      let merged = reset ? [] : saved.rows
      for (let scan = 0; scan < 3; scan++) {
        const page = await request<Page>(
          '/feed/' + tab + '?limit=20&cursor=' + encodeURIComponent(next),
          'GET',
          undefined,
          token,
          ctrl.signal,
        )
        if (ctrl.signal.aborted) return
        if (!reset) merged = saved.rows
        const fresh = page.items.filter((v) => !merged.some((x) => x.id === v.id))
        next = page.next_cursor
        if (fresh.length || !next) {
          merged = [...merged, ...fresh]
          break
        }
      }
      const trim = Math.max(0, merged.length - 120)
      if (trim) {
        offset.current = trim
        setIndex((i) => Math.max(0, i - trim))
        setCenter((i) => Math.max(0, i - trim))
      }
      setRows(merged.slice(trim))
      setCursor(next)
    } catch (e) {
      if (!ctrl.signal.aborted) onError(e, setError)
    } finally {
      if (!ctrl.signal.aborted) {
        setBusy(false)
        loading.current = null
      }
    }
  }
  useLayoutEffect(() => {
    const reporter = new Reporter(token, tab)
    const engine = new Scheduler(view.current!, token, setStatus, onExit, reporter.event)
    scheduler.current = engine
    const clock = setInterval(() => setTime(engine.time), 200)
    const size = new ResizeObserver(() => {
      const el = view.current
      if (el && !moving.current) el.scrollTop = saved.index * el.clientHeight
    })
    size.observe(view.current!)
    return () => {
      saved.time = engine.time
      loading.current?.abort()
      loading.current = null
      attempted.current = false
      size.disconnect()
      clearInterval(clock)
      clearTimeout(settle.current)
      clearTimeout(tap.current)
      clearTimeout(hold.current)
      engine.destroy()
      reporter.destroy()
      scheduler.current = null
    }
  }, [token])
  useLayoutEffect(() => {
    scheduler.current?.setMuted(muted)
  }, [muted])
  useLayoutEffect(() => {
    const el = view.current!
    saved.rows = rows
    saved.index = index
    saved.cursor = cursor
    if (!clip) return
    if (restoring.current || offset.current) {
      el.scrollTop = index * el.clientHeight
      restoring.current = false
      offset.current = 0
    }
    if (!moving.current) {
      scheduler.current?.activate(clip, rows[index + 1], saved.time)
      saved.time = 0
    }
  }, [rows, index, cursor])
  useEffect(() => {
    if (
      !busy &&
      !error &&
      ((!attempted.current && !rows.length && !cursor) ||
        (cursor && rows.length > 0 && rows.length - index <= 5))
    )
      void fetchPage()
  }, [index, rows.length, busy, error, cursor])
  function move(by: number) {
    const viewport = view.current!
    const target = Math.max(0, Math.min(rows.length - 1, index + by))
    viewport.scrollTo({ top: target * viewport.clientHeight, behavior: 'smooth' })
  }
  function scroll() {
    const el = view.current!
    if (!rows.length) return
    moving.current = true
    scheduler.current?.suspend()
    clearTimeout(tap.current)
    tap.current = 0
    endHold()
    setCenter(Math.max(0, Math.min(rows.length - 1, Math.round(el.scrollTop / el.clientHeight))))
    clearTimeout(settle.current)
    settle.current = window.setTimeout(() => {
      const i = Math.max(0, Math.min(saved.rows.length - 1, Math.round(el.scrollTop / el.clientHeight)))
      moving.current = false
      setCenter(i)
      setIndex(i)
      const target = saved.rows[i]
      if (target && i === saved.index) scheduler.current?.activate(target, saved.rows[i + 1])
      setTime(0)
      setNotice('')
    }, 100)
  }
  useEffect(() => {
    const keys = (e: KeyboardEvent) => {
      if (
        document.querySelector('dialog[open]') ||
        e.target instanceof HTMLInputElement ||
        e.altKey ||
        e.ctrlKey ||
        e.metaKey
      )
        return
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        e.preventDefault()
        move(e.key === 'ArrowDown' ? 1 : -1)
      } else if (e.code === 'Space' && !(e.target instanceof HTMLButtonElement)) {
        e.preventDefault()
        scheduler.current?.toggle()
      } else if (e.key.toLowerCase() === 'm') sound()
    }
    window.addEventListener('keydown', keys)
    return () => window.removeEventListener('keydown', keys)
  })
  function endHold() {
    clearTimeout(hold.current)
    point.current = null
    scheduler.current?.rate(1)
    setSpeed(false)
  }
  function down(e: PointerEvent) {
    if (e.button !== 0 || moving.current) return
    point.current = { x: e.clientX, y: e.clientY, held: false }
    e.currentTarget.setPointerCapture(e.pointerId)
    hold.current = window.setTimeout(() => {
      if (point.current) {
        point.current.held = true
        scheduler.current?.rate(2)
        setSpeed(true)
      }
    }, 450)
  }
  function up(e: PointerEvent) {
    const p = point.current
    endHold()
    if (!p || p.held || Math.hypot(e.clientX - p.x, e.clientY - p.y) > 10 || moving.current) return
    if (tap.current) {
      clearTimeout(tap.current)
      tap.current = 0
      setBurst((b) => b + 1)
      view.current?.querySelector<HTMLButtonElement>('.reactions button[aria-label="点赞"]')?.click()
    } else
      tap.current = window.setTimeout(() => {
        tap.current = 0
        scheduler.current?.toggle()
      }, 230)
  }
  async function follow() {
    if (!user) {
      location.hash = 'login'
      return
    }
    if (pending || !clip?.relationship) return
    const on = !clip.relationship.following
    setPending(true)
    setNotice('')
    try {
      await request('/users/' + clip.author.id + '/follow', on ? 'PUT' : 'DELETE', undefined, token)
      if (!following) invalidate()
      if (!on && following) {
        void fetchPage(true)
        return
      }
      setRows((old) =>
        old.map((v) =>
          v.author.id === clip.author.id && v.relationship
            ? { ...v, relationship: { ...v.relationship, following: on } }
            : v,
        ),
      )
    } catch (e) {
      onError(e, setNotice)
    } finally {
      setPending(false)
    }
  }
  const author = clip?.author
  const start = Math.max(0, center - 2)
  return (
    <>
      <div className="reel" ref={view} onScroll={scroll}>
        <div className="track" style={{ height: rows.length * 100 + '%' }}>
          {rows.slice(start, center + 3).map((v, i) => {
            const active = start + i === index
            return (
              <section
                className="moment"
                key={v.id}
                style={{ top: ((start + i) / rows.length) * 100 + '%', height: 100 / rows.length + '%' }}
                aria-hidden={!active}
              >
                <img className="wash" src={v.cover_url} alt="" />
                <div
                  className="film"
                  data-slot={v.id}
                  style={{ backgroundImage: 'url("' + v.cover_url + '")' }}
                />
                {active && (
                  <>
                    <div
                      className="hit-area"
                      onPointerDown={down}
                      onPointerUp={up}
                      onPointerCancel={endHold}
                      onContextMenu={(e) => e.preventDefault()}
                    />
                    {burst > 0 && (
                      <Heart key={burst} className="heart-burst" fill="currentColor" size={86} />
                    )}
                    {speed && <div className="speed">2× 快进</div>}
                    {(phase === 'paused' || phase === 'blocked') && (
                      <button
                        className="resume"
                        onClick={() => scheduler.current?.toggle()}
                        aria-label="播放"
                      >
                        <Play size={39} fill="currentColor" />
                      </button>
                    )}
                    {phase === 'loading' && <LoaderCircle className="spin reel-loading" />}
                    {phase === 'error' && (
                      <button className="recover" onClick={() => scheduler.current?.reload()}>
                        <RotateCcw size={18} />
                        {status.message} 重试
                      </button>
                    )}
                    <div className="caption-bar">
                      <div className="creator">
                        <a href={'#author/' + author.id}>
                          {author.avatar_url ? (
                            <img alt="" src={author.avatar_url} />
                          ) : (
                            <UserRound size={18} />
                          )}
                          @{author.nickname || author.username}
                        </a>
                        {user?.id !== author.id && v.relationship && (
                          <button
                            disabled={pending}
                            onClick={follow}
                            className={v.relationship.following ? 'joined' : ''}
                          >
                            {v.relationship.following
                              ? v.relationship.followed_by
                                ? '互相关注'
                                : '已关注'
                              : v.relationship.followed_by
                                ? '回关'
                                : '+ 关注'}
                          </button>
                        )}
                      </div>
                      <h1>{v.title}</h1>
                      <small>{v.view_count} 次播放</small>
                      {v.description && <p>{v.description}</p>}
                    </div>
                    <aside className="rail">
                      {v.interaction ? (
                        <Controls
                          initial={v.interaction}
                          token={token}
                          onExit={onExit}
                          onUpdate={(item) =>
                            setRows((old) =>
                              old.map((x) => (x.id === item.id ? { ...x, interaction: item } : x)),
                            )
                          }
                        />
                      ) : (
                        <button onClick={() => fetchPage(true)}>刷新互动</button>
                      )}
                      <Comments
                        id={v.id}
                        count={v.comment_count}
                        panel={(open) => scheduler.current?.panel(open)}
                        token={token}
                        onExit={onExit}
                        onCount={(count) =>
                          setRows((old) =>
                            old.map((x) => (x.id === v.id ? { ...x, comment_count: count } : x)),
                          )
                        }
                      />
                      <button aria-label={muted ? '开启声音' : '静音'} onClick={sound}>
                        {muted ? <VolumeX /> : <Volume2 />}
                      </button>
                    </aside>
                    <div className="scrub">
                      <button
                        aria-label={phase === 'playing' ? '暂停' : '继续'}
                        onClick={() => scheduler.current?.toggle()}
                      >
                        {phase === 'playing' ? <Pause size={16} /> : <Play size={16} />}
                      </button>
                      <span>{stamp(time)}</span>
                      <input
                        aria-label="播放进度"
                        type="range"
                        min={0}
                        max={total}
                        step={0.05}
                        value={Math.min(time, total)}
                        onChange={(e) => {
                          const t = Number(e.target.value)
                          scheduler.current?.seek(t)
                          setTime(t)
                        }}
                      />
                      <span>{stamp(total)}</span>
                    </div>
                  </>
                )}
              </section>
            )
          })}
        </div>
      </div>
      <div className="steps">
        <button onClick={() => move(-1)} disabled={!index} aria-label="上一条">
          <ArrowUp />
        </button>
        <button onClick={() => move(1)} disabled={index >= rows.length - 1} aria-label="下一条">
          <ArrowDown />
        </button>
      </div>
      <button
        className="reload-feed"
        aria-label="刷新视频"
        onClick={() => fetchPage(true)}
        disabled={busy}
      >
        <RotateCcw size={18} />
      </button>
      {!clip && (
        <div className="blank">
          {busy ? (
            <LoaderCircle className="spin" />
          ) : (
            <>
              {' '}
              <h1>{error || (following ? '关注的作者还没有公开作品' : '还没有公开视频')}</h1>
              {error || cursor ? (
                <button className="cta" onClick={() => fetchPage()}>
                  重试
                </button>
              ) : following ? (
                <a className="cta" href="#home">
                  去发现作者
                </a>
              ) : (
                <a href={user ? '#studio' : '#login'} className="cta">
                  发布第一条视频
                </a>
              )}
            </>
          )}
        </div>
      )}
      {clip && (notice || error) && (
        <button className="short-notice" onClick={() => (error ? fetchPage() : setNotice(''))}>
          {notice || error}
        </button>
      )}
      {clip && index === rows.length - 1 && exhausted && (
        <small className="caught">已看完，向上回看</small>
      )}
    </>
  )
}
