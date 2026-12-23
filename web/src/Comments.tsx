import { useState, useEffect, useRef, type FormEvent } from 'react'
import { MessageCircle, X, Heart, Send, Trash2, ChevronDown, ChevronUp } from 'lucide-react'
import { ApiError, describe, INVALID_SESSION, request, type User } from './api'
import './comments.css'

type Person = User & { nickname: string; avatar_url: string }
type Entry = {
  id: string
  body?: string
  created_at: string
  deleted: boolean
  author?: Person
  is_creator?: boolean
  can_delete?: boolean
  liked?: boolean
  like_count?: number
  reply_count: number
  parent_id?: string
  root_id?: string
  reply_to?: { id: string; name: string }
}
type Page = { items: Entry[]; next_cursor: string; total: number }
type Props = {
  id: string
  count: number
  token: string
  onExit: (message: string) => void
  onCount?: (count: number) => void
  panel?: (open: boolean) => void
}
const person = (entry: Entry) => entry.author?.nickname || entry.author?.username || '已删除用户'
const date = new Intl.DateTimeFormat('zh-CN', {
  month: 'short',
  day: 'numeric',
  hour: '2-digit',
  minute: '2-digit',
})
export function Comments(props: Props) {
  const [open, setOpen] = useState(false)
  const [count, setCount] = useState(props.count)
  useEffect(() => setCount(props.count), [props.count])
  return (
    <>
      <button className="open-comments" aria-label="评论" onClick={() => setOpen(true)}>
        <MessageCircle size={19} />
        {count}
      </button>
      {open && (
        <Panel
          {...props}
          count={count}
          close={() => {
            setOpen(false)
            props.onCount?.(count)
          }}
          onCount={setCount}
        />
      )}
    </>
  )
}

function Panel({ id, count, token, onExit, onCount, panel, close }: Props & { close: () => void }) {
  const base = '/videos/' + id + '/comments'
  const dialog = useRef<HTMLDialogElement>(null)
  const input = useRef<HTMLTextAreaElement>(null)
  const stream = useRef<HTMLDivElement>(null)
  const key = useRef<{ text: string; parent?: string; id: string } | undefined>(undefined)
  const [order, setOrder] = useState<'latest' | 'hot'>('latest')
  const [root, setRoot] = useState<Page>()
  const [threads, setThreads] = useState<Record<string, Page>>({})
  const [reply, setReply] = useState<Entry>()
  const [text, setText] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')
  const pending = useRef(false)
  const live = useRef<AbortController | null>(null)
  useEffect(() => {
    const el = dialog.current!
    el.showModal()
    const controller = new AbortController()
    live.current = controller
    panel?.(true)
    const target = panel ? null : el.closest('article')?.querySelector('video')
    const resume = target && !target.paused
    if (resume) target.pause()
    return () => {
      controller.abort()
      el.close()
      panel?.(false)
      if (resume && target?.isConnected && !document.hidden) void target.play().catch(() => {})
    }
  }, [])
  async function load(parent?: string, cursor = '', sort = order) {
    const path = parent
      ? base + '/' + parent + '/replies?limit=10'
      : base + '?sort=' + sort + '&limit=20'
    const signal = live.current!.signal
    const data = await request<Page>(
      path + '&cursor=' + encodeURIComponent(cursor),
      'GET',
      undefined,
      token,
      signal,
    )
    if (signal.aborted) return
    const merge = (old?: Page) =>
      cursor && old
        ? {
            ...data,
            items: [...old.items, ...data.items.filter((c) => !old.items.some((o) => o.id === c.id))],
          }
        : data
    if (parent) setThreads((old) => ({ ...old, [parent]: merge(old[parent]) }))
    else setRoot(merge)
    onCount?.(data.total)
  }
  async function run(task: () => Promise<void>) {
    if (pending.current) return
    pending.current = true
    setBusy(true)
    setError('')
    setNotice('')
    const signal = live.current!.signal
    try {
      await task()
    } catch (e) {
      if (!signal.aborted) {
        if (e instanceof ApiError && e.code === INVALID_SESSION) onExit(e.message)
        else setError(describe(e))
      }
    } finally {
      if (!signal.aborted) {
        pending.current = false
        setBusy(false)
      }
    }
  }
  useEffect(() => {
    pending.current = false
    void run(() => load())
  }, [id, order])
  function respond(c: Entry) {
    if (!token) {
      location.hash = 'login'
      return
    }
    setReply(c)
    input.current?.focus()
  }
  async function submit(e: FormEvent) {
    e.preventDefault()
    const body = text.trim(),
      parent = reply?.id
    if (!body || Array.from(body).length > 500) return
    if (!key.current || key.current.text !== body || key.current.parent !== parent)
      key.current = { text: body, parent, id: crypto.randomUUID() }
    const operation = key.current.id
    await run(async () => {
      await request(base, 'POST', { body, parent_id: parent }, token, live.current!.signal, operation)
      key.current = undefined
      setText('')
      setReply(undefined)
      if (reply) {
        const rootID = reply.root_id || reply.id
        setRoot(
          (old) =>
            old && {
              ...old,
              items: old.items.map((c) =>
                c.id === rootID ? { ...c, reply_count: c.reply_count + 1 } : c,
              ),
            },
        )
        await load(rootID)
        setNotice('回复已发布')
      } else {
        stream.current?.scrollTo(0, 0)
        if (order === 'hot') setOrder('latest')
        else await load()
        setNotice('评论已发布')
      }
    })
  }
  function like(c: Entry) {
    if (!token) {
      location.hash = 'login'
      return
    }
    void run(async () => {
      const state = await request<{ liked: boolean; changed: boolean }>(
        base + '/' + c.id + '/like',
        c.liked ? 'DELETE' : 'PUT',
        undefined,
        token,
        live.current!.signal,
        crypto.randomUUID(),
      )
      const change = (x: Entry) => {
        if (x.id !== c.id) return x
        const delta = Number(state.liked) - Number(!!x.liked)
        return { ...x, liked: state.liked, like_count: Math.max(0, (x.like_count ?? 0) + delta) }
      }
      const r = c.root_id
      if (r) setThreads((old) => ({ ...old, [r]: { ...old[r], items: old[r].items.map(change) } }))
      else setRoot((old) => old && { ...old, items: old.items.map(change) })
    })
  }
  function remove(c: Entry) {
    if (!confirm('删除这条评论？其他人的回复会保留。')) return
    void run(async () => {
      await request(base + '/' + c.id, 'DELETE', undefined, token, live.current!.signal)
      if (reply?.id === c.id) setReply(undefined)
      setThreads({})
      await load()
      setNotice('评论已删除')
    })
  }
  function render(c: Entry) {
    const thread = threads[c.id]
    return (
      <article className={'remark' + (c.root_id ? ' nested' : '')} key={c.id}>
        {c.author ? (
          <a className="comment-face" href={'#author/' + c.author.id}>
            {c.author.avatar_url ? <img src={c.author.avatar_url} alt="" /> : Array.from(person(c))[0]}
          </a>
        ) : (
          <span className="comment-face">—</span>
        )}
        <div className="remark-body">
          {c.deleted ? (
            <p className="tombstone">原评论已删除</p>
          ) : (
            <>
              <div className="remark-meta">
                <a href={'#author/' + c.author?.id}>{person(c)}</a>
                {c.is_creator && <b>作者</b>}
              </div>
              <p>
                {c.parent_id && c.parent_id !== c.root_id && (
                  <>
                    回复{' '}
                    {c.reply_to ? (
                      <a href={'#author/' + c.reply_to.id}>@{c.reply_to.name}</a>
                    ) : (
                      '已删除评论'
                    )}
                    {'：'}　
                  </>
                )}
                {c.body}
              </p>
              <div className="remark-actions">
                <time>{date.format(new Date(c.created_at))}</time>
                <button disabled={busy} onClick={() => respond(c)}>
                  回复
                </button>
                {c.can_delete && (
                  <button disabled={busy} onClick={() => remove(c)} aria-label="删除评论">
                    <Trash2 size={14} />
                  </button>
                )}
                <button
                  aria-label={c.liked ? '取消评论点赞' : '点赞评论'}
                  aria-pressed={c.liked}
                  disabled={busy}
                  onClick={() => like(c)}
                >
                  <Heart size={16} fill={c.liked ? 'currentColor' : 'none'} />
                  {c.like_count || ''}
                </button>
              </div>
            </>
          )}
          {c.reply_count > 0 && !c.root_id && (
            <button
              className="thread-toggle"
              disabled={busy}
              onClick={() => {
                if (thread)
                  setThreads((old) => {
                    const copy = { ...old }
                    delete copy[c.id]
                    return copy
                  })
                else void run(() => load(c.id))
              }}
            >
              {thread ? (
                <>
                  <ChevronUp size={15} />
                  收起回复
                </>
              ) : (
                <>
                  <ChevronDown size={15} />
                  展开 {c.reply_count} 条回复
                </>
              )}
            </button>
          )}
          {thread && (
            <>
              {thread.items.map(render)}
              {thread.next_cursor && (
                <button
                  className="thread-toggle"
                  disabled={busy}
                  onClick={() => run(() => load(c.id, thread.next_cursor))}
                >
                  更多回复
                </button>
              )}
            </>
          )}
        </div>
      </article>
    )
  }
  return (
    <dialog
      ref={dialog}
      className="discussion"
      aria-label="视频评论"
      onCancel={close}
      onClick={(e) => {
        if (e.target === dialog.current) close()
      }}
    >
      <div className="discussion-grid">
        <header>
          <strong>{count} 条评论</strong>
          <button aria-pressed={order === 'latest'} disabled={busy} onClick={() => setOrder('latest')}>
            最新
          </button>
          <button aria-pressed={order === 'hot'} disabled={busy} onClick={() => setOrder('hot')}>
            热门
          </button>
          <button onClick={close} aria-label="关闭评论">
            <X size={20} />
          </button>
        </header>
        <div ref={stream} className="discussion-scroll">
          {root?.items.map(render)}
          {!busy && !error && root?.items.length === 0 && (
            <div className="no-comments">
              <MessageCircle size={36} />
              还没有评论，来聊聊吧
            </div>
          )}
          {busy && <small role="status">处理中…</small>}
          {root?.next_cursor && (
            <button
              className="thread-toggle"
              disabled={busy}
              onClick={() => run(() => load(undefined, root.next_cursor))}
            >
              更多评论
            </button>
          )}
        </div>
        <div className="composer">
          {error && (
            <p role="alert">
              {error} <button onClick={() => run(() => load())}>重新加载</button>
            </p>
          )}
          {notice && <small role="status">{notice}</small>}
          {token ? (
            <>
              <div>
                {reply && (
                  <button disabled={busy} onClick={() => setReply(undefined)}>
                    回复 @{person(reply)} <X size={14} />
                  </button>
                )}
              </div>
              <form onSubmit={submit}>
                <textarea
                  ref={input}
                  disabled={busy}
                  rows={2}
                  value={text}
                  onChange={(e) => setText(e.target.value)}
                  aria-label="评论内容"
                  placeholder={reply ? '写下回复…' : '说说你的想法…'}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' && (e.ctrlKey || e.metaKey))
                      e.currentTarget.form?.requestSubmit()
                  }}
                />
                <span>{Array.from(text.trim()).length}/500</span>
                <button
                  aria-label="发送评论"
                  disabled={busy || !text.trim() || Array.from(text.trim()).length > 500}
                >
                  <Send size={18} />
                </button>
              </form>
            </>
          ) : (
            <a href="#login">登录后参与讨论</a>
          )}
        </div>
      </div>
    </dialog>
  )
}
