import { useEffect, useRef, useState, type ReactNode } from 'react'
import {
  Check,
  CircleAlert,
  CloudUpload,
  Film,
  FolderOpen,
  HardDrive,
  LoaderCircle,
  Play,
  RefreshCw,
  Timer,
  X,
} from 'lucide-react'
import { ApiError, describe, INVALID_SESSION, type User } from './api'
import { uploads, transfer, watch, type Asset } from './uploads'
import './studio.css'

const sizeLabel = (bytes: number) =>
  bytes < 1e6 ? Math.ceil(bytes / 1000) + ' KB' : (bytes / 1e6).toFixed(1) + ' MB'
const formatDate = new Intl.DateTimeFormat('zh-CN', {
  month: 'short',
  day: 'numeric',
  hour: '2-digit',
  minute: '2-digit',
})

function Dialog({ label, close, children }: { label: string; close: () => void; children: ReactNode }) {
  const el = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const dialog = el.current!
    dialog.showModal()
    return () => dialog.close()
  }, [])
  return (
    <dialog
      ref={el}
      aria-label={label}
      onCancel={close}
      onClick={(e) => {
        if (e.target === el.current) close()
      }}
    >
      <div className="dialog-content">
        <button className="icon dismiss" aria-label="关闭" onClick={close}>
          <X size={18} />
        </button>
        {children}
      </div>
    </dialog>
  )
}

type Props = {
  user: User
  token: string
  dark: boolean
  themeButton: ReactNode
  children: ReactNode
  onExit: (message: string) => void
}

export default function Studio({ user, token, dark, themeButton, children, onExit }: Props) {
  const [items, setItems] = useState<Asset[]>([])
  const [more, setMore] = useState(false)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [profile, setProfile] = useState(false)
  const [dragging, setDragging] = useState(false)
  const [active, setActive] = useState<File | null>(null)
  const [progress, setProgress] = useState(0)
  const [preview, setPreview] = useState<{ asset: Asset; url: string } | null>(null)
  const [pending, setPending] = useState('')
  const input = useRef<HTMLInputElement>(null)
  const current = useRef<AbortController | null>(null)
  const sessionError = (err: unknown) => {
    if (err instanceof ApiError && err.code === INVALID_SESSION) {
      onExit(err.message)
      return true
    }
    return false
  }
  function report(err: unknown) {
    if (!sessionError(err)) setError(describe(err))
  }
  function put(asset: Asset) {
    setItems((old) => {
      const existing = old.find((a) => a.id === asset.id)
      if (asset.failure === 'cancelled' || asset.state === 'deleted' || asset.state === 'expired')
        return old.filter((a) => a.id !== asset.id)
      if (!existing) return [asset, ...old]
      return old.map((a) => (a.id === asset.id && a.version <= asset.version ? asset : a))
    })
  }

  async function load(before?: string, signal?: AbortSignal) {
    setLoading(true)
    setError('')
    try {
      const page = await uploads.list(token, before, signal)
      if (signal?.aborted) return
      setItems((old) =>
        before ? [...old, ...page.items.filter((a) => !old.some((v) => v.id === a.id))] : page.items,
      )
      setMore(page.has_more)
    } catch (err) {
      if (!signal?.aborted) report(err)
    } finally {
      if (!signal?.aborted) setLoading(false)
    }
  }
  useEffect(() => {
    const abort = new AbortController()
    void load(undefined, abort.signal)
    return () => {
      abort.abort()
      current.current?.abort()
    }
  }, [token])

  const watching = items
    .filter((a) => a.state === 'verifying')
    .slice(0, 3)
    .map((a) => a.id)
    .join(',')
  useEffect(() => {
    if (!watching) return
    const ac = new AbortController()
    const timers = new Set<number>()
    async function follow(id: string, delay = 500) {
      if (ac.signal.aborted) return
      let done = false
      let retry = 500
      try {
        await watch(token, id, ac.signal, (a) => {
          if (ac.signal.aborted) return
          done = a.state !== 'verifying'
          put(a)
        })
      } catch (err) {
        if (ac.signal.aborted || sessionError(err)) return
        if (err instanceof ApiError && err.code === 10005) {
          void load()
          return
        }
        retry = Math.min(delay * 2, 10000)
      }
      if (!done && !ac.signal.aborted) {
        const timer = window.setTimeout(() => {
          timers.delete(timer)
          void follow(id, retry)
        }, retry)
        timers.add(timer)
      }
    }
    watching.split(',').forEach((id) => void follow(id))
    return () => {
      ac.abort()
      timers.forEach((t) => clearTimeout(t))
    }
  }, [token, watching])

  async function choose(file?: File) {
    if (!file || current.current || loading || pending) return
    if (!/\.mp4$/i.test(file.name) || !file.size || file.size > 500_000_000) {
      setError('请选择不超过 500 MB 的非空 MP4 文件。')
      return
    }
    const ac = new AbortController()
    current.current = ac
    setActive(file)
    setProgress(0)
    setError('')
    let id = ''
    try {
      const grant = await uploads.apply(token, crypto.randomUUID(), file)
      id = grant.asset.id
      await transfer(grant, file, ac.signal, setProgress)
      if (!ac.signal.aborted) put(await uploads.confirm(token, id))
    } catch (err) {
      if (!ac.signal.aborted) {
        if (!sessionError(err)) setError(err instanceof Error ? err.message : describe(err))
        if (id) {
          const page = await uploads.list(token).catch(() => null)
          if (page) {
            setItems(page.items)
            setMore(page.has_more)
          }
        }
      }
    } finally {
      if (ac.signal.aborted && id) {
        try {
          await uploads.cancel(token, id)
        } catch (err) {
          report(err)
        }
      }
      current.current = null
      setActive(null)
    }
  }

  async function action(a: Asset, op: 'cancel' | 'confirm' | 'preview') {
    setPending(a.id)
    setError('')
    try {
      if (op === 'cancel') {
        await uploads.cancel(token, a.id)
        setItems((old) => old.filter((item) => item.id !== a.id))
      } else if (op === 'confirm') put(await uploads.confirm(token, a.id))
      else setPreview({ asset: a, url: (await uploads.preview(token, a.id)).url })
    } catch (err) {
      if (err instanceof ApiError && err.code === 12002) await load()
      report(err)
    } finally {
      setPending('')
    }
  }

  const busy = !!active || !!pending || loading
  return (
    <main className={'layout studio' + (dark ? ' dark' : '')}>
      <header className="studio-bar">
        <div>
          <div className="brand">
            <img src="/mark.svg" alt="" />
            FrameTide
          </div>
          <span className="studio-tag">创作中心</span>
          {themeButton}
          <button className="account-open" onClick={() => setProfile(true)} aria-label="我的账号">
            <b>{Array.from(user.username)[0]}</b>
            <span>{user.username}</span>
          </button>
        </div>
      </header>
      <div className="workspace">
        <section className="uploader">
          <div className="upload-copy">
            <h1>上传视频</h1>
            <p>校验通过后，视频会自动存入私密草稿箱。</p>
            <ul>
              <li>
                <Film />
                MP4 · H.264，音轨可选 AAC
              </li>
              <li>
                <HardDrive />
                文件不超过 500 MB
              </li>
              <li>
                <Timer />
                时长 1 秒至 5 分钟
              </li>
            </ul>
          </div>
          <div
            className={'drop' + (dragging ? ' dragging' : '')}
            onDragOver={(e) => {
              e.preventDefault()
              if (!busy) setDragging(true)
            }}
            onDragLeave={() => setDragging(false)}
            onDrop={(e) => {
              e.preventDefault()
              setDragging(false)
              void choose(e.dataTransfer.files[0])
            }}
          >
            <input
              hidden
              ref={input}
              type="file"
              accept=".mp4,video/mp4"
              onChange={(e) => {
                void choose(e.target.files?.[0])
                e.target.value = ''
              }}
            />
            {active ? (
              <div className="progress" role="status">
                <strong>{active.name}</strong>
                <progress max={100} value={progress} />
                <span>{progress === 100 ? '正在确认上传…' : '上传中 · ' + progress + '%'}</span>
                {progress < 100 && (
                  <button className="link" onClick={() => current.current?.abort()}>
                    取消上传
                  </button>
                )}
              </div>
            ) : (
              <>
                <CloudUpload className="cloud" size={46} />
                <strong>拖放视频到这里</strong>
                <button className="primary" disabled={busy} onClick={() => input.current?.click()}>
                  选择视频
                </button>
              </>
            )}
          </div>
        </section>
        {error && (
          <p role="alert" className="error">
            {error}
          </p>
        )}
        <section className="library">
          <div className="library-head">
            <h2>我的上传</h2>
            <button
              className="icon"
              aria-label="刷新列表"
              title="刷新列表"
              disabled={busy}
              onClick={() => load()}
            >
              <RefreshCw size={18} className={loading ? 'spin' : ''} />
            </button>
          </div>
          {items.length === 0 && (
            <div className="empty">
              <FolderOpen size={35} />
              <p>{loading ? '正在加载…' : '还没有上传记录'}</p>
            </div>
          )}
          {items.map((a) => {
            const ready = a.state === 'ready',
              checking = a.state === 'verifying',
              waiting = a.state === 'pending'
            const label = ready ? '草稿' : checking ? '正在校验' : waiting ? '待确认' : '校验失败'
            return (
              <article className="entry" key={a.id}>
                <div className={'badge ' + (ready ? 'ready' : waiting || checking ? 'waiting' : 'bad')}>
                  {ready ? (
                    <Check />
                  ) : checking ? (
                    <LoaderCircle className="spin" />
                  ) : waiting ? (
                    <Timer />
                  ) : (
                    <CircleAlert />
                  )}
                </div>
                <div className="info">
                  <strong>{label}</strong>
                  <span>
                    {formatDate.format(new Date(a.created_at))} · {sizeLabel(a.size)}
                    {ready &&
                      ' · ' +
                        a.width +
                        ' × ' +
                        a.height +
                        ' · ' +
                        ((a.duration_ms ?? 0) / 1000).toFixed(1) +
                        ' 秒'}
                  </span>
                  {a.failure && (
                    <p className="error">
                      {a.failure === 'invalid_size'
                        ? '文件大小与申请不符'
                        : '请检查 MP4 编码、时长和文件完整性。'}
                    </p>
                  )}
                </div>
                <div className="entry-actions">
                  {ready && (
                    <button className="link" disabled={busy} onClick={() => action(a, 'preview')}>
                      <Play size={16} />
                      预览
                    </button>
                  )}
                  {waiting && (
                    <button className="link" disabled={busy} onClick={() => action(a, 'confirm')}>
                      确认上传
                    </button>
                  )}
                  {!ready && (
                    <button
                      className="icon"
                      title="移除上传"
                      aria-label="移除上传"
                      disabled={busy}
                      onClick={() => action(a, 'cancel')}
                    >
                      <X size={18} />
                    </button>
                  )}
                </div>
              </article>
            )
          })}
          {more && (
            <button className="secondary" disabled={busy} onClick={() => load(items.at(-1)?.id)}>
              加载更多
            </button>
          )}
        </section>
      </div>
      {profile && (
        <Dialog label="账号" close={() => setProfile(false)}>
          {children}
        </Dialog>
      )}
      {preview && (
        <Dialog label="草稿预览" close={() => setPreview(null)}>
          <h2>草稿预览</h2>
          <Player asset={preview.asset} initialURL={preview.url} token={token} onError={report} />
        </Dialog>
      )}
    </main>
  )
}

function Player({
  asset,
  initialURL,
  token,
  onError,
}: {
  asset: Asset
  initialURL: string
  token: string
  onError: (err: unknown) => void
}) {
  const [failed, setFailed] = useState(false)
  const refresh = useRef(false)
  return (
    <>
      <video
        controls
        playsInline
        autoPlay
        src={initialURL}
        onError={async (e) => {
          const el = e.currentTarget
          if (refresh.current) {
            setFailed(true)
            return
          }
          refresh.current = true
          const time = el.currentTime
          try {
            const { url } = await uploads.preview(token, asset.id)
            if (!el.isConnected) return
            el.src = url
            el.currentTime = time
          } catch (err) {
            setFailed(true)
            onError(err)
          }
        }}
      />
      {failed && <p className="error">无法继续播放，请关闭后重新预览。</p>}
    </>
  )
}
