import { useEffect, useRef, useState } from 'react'
import { Bookmark, Heart, FolderPlus, FolderOpen, Trash2, Pencil, X } from 'lucide-react'
import { ApiError, describe, INVALID_SESSION, request } from './api'
import './interactions.css'

export type Summary = {
  id: string
  liked: boolean
  favorited: boolean
  like_count: number
  favorite_count: number
  folder_ids: string[]
}
type Folder = { id: string; name: string; count: number }
type Result<T> = { items: T[] }
type Props = { token: string; onExit: (msg: string) => void }
function report(e: unknown, onExit: Props['onExit'], set: (s: string) => void) {
  if (e instanceof ApiError && e.code === INVALID_SESSION) onExit(e.message)
  else set(describe(e))
}
export function useReactions(ids: string, token: string, onExit: Props['onExit'], refresh: number) {
  const [items, setItems] = useState<Record<string, Summary>>({})
  const [error, setError] = useState('')
  useEffect(() => {
    if (!ids) return
    const ctrl = new AbortController()
    setError('')
    const list = ids.split(',')
    async function load() {
      for (let i = 0; i < list.length; i += 100) {
        const result = await request<Result<Summary>>(
          '/interactions?ids=' + list.slice(i, i + 100).join(','),
          'GET',
          undefined,
          token,
          ctrl.signal,
        )
        if (!ctrl.signal.aborted)
          setItems((old) => ({ ...old, ...Object.fromEntries(result.items.map((r) => [r.id, r])) }))
      }
    }
    void load().catch((e) => {
      if (!ctrl.signal.aborted) report(e, onExit, setError)
    })
    return () => ctrl.abort()
  }, [ids, token, onExit, refresh])
  return { items, error }
}
async function like(id: string, on: boolean, token: string) {
  const key = crypto.randomUUID()
  const send = () =>
    request<{ liked: boolean }>(
      '/videos/' + id + '/like',
      on ? 'PUT' : 'DELETE',
      undefined,
      token,
      undefined,
      key,
    )
  try {
    return await send()
  } catch (e) {
    if (e instanceof ApiError && e.code !== 10004) throw e
    const delay = e instanceof ApiError ? e.retryMs : 0
    await new Promise((resolve) => setTimeout(resolve, delay || 500))
    return send()
  }
}
export function Controls({
  initial,
  token,
  onExit,
  changed,
  onUpdate,
}: { initial: Summary; changed?: () => void; onUpdate?: (item: Summary) => void } & Props) {
  const [item, setItem] = useState(initial)
  const [busy, setBusy] = useState(false)
  const [edit, setEdit] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    setItem(initial)
  }, [initial])
  async function toggle(action: 'like' | 'favorite', folders?: string[]) {
    if (!token) {
      location.hash = 'login'
      return
    }
    if (busy) return
    setBusy(true)
    setError('')
    const data = { ...item }
    const liking = action === 'like'
    const on = liking ? !data.liked : !!folders
    if (liking) {
      data.liked = on
      data.like_count = Math.max(0, item.like_count + (on ? 1 : -1))
      setItem(data)
    }
    try {
      if (liking) {
        const result = await like(item.id, on, token)
        if (result.liked !== on) setItem(item)
        else onUpdate?.(data)
      } else {
        await request(
          '/videos/' + item.id + '/favorite',
          on ? 'PUT' : 'DELETE',
          on ? { folder_ids: folders } : undefined,
          token,
        )
        const updated = {
          ...item,
          favorited: on,
          folder_ids: folders || [],
          favorite_count: Math.max(0, item.favorite_count + Number(on) - Number(item.favorited)),
        }
        setItem(updated)
        onUpdate?.(updated)
        setEdit(false)
      }
      changed?.()
    } catch (e) {
      setItem(item)
      report(e, onExit, setError)
      if (liking) {
        try {
          const fresh = await request<Result<Summary>>(
            '/interactions?ids=' + item.id,
            'GET',
            undefined,
            token,
          )
          if (fresh.items[0]) setItem(fresh.items[0])
        } catch {
          /* Keep the error visible until retry. */
        }
      }
    } finally {
      setBusy(false)
    }
  }
  return (
    <>
      <div className="reactions">
        <button
          disabled={busy}
          aria-label={item.liked ? '取消点赞' : '点赞'}
          aria-pressed={item.liked}
          onClick={() => toggle('like')}
        >
          <Heart size={19} fill={item.liked ? 'currentColor' : 'none'} />
          {item.like_count}
        </button>
        <button
          disabled={busy}
          aria-label={item.favorited ? '管理收藏' : '收藏'}
          aria-pressed={item.favorited}
          onClick={() => {
            if (!token) location.hash = 'login'
            else {
              setError('')
              setEdit(true)
            }
          }}
        >
          <Bookmark size={19} fill={item.favorited ? 'currentColor' : 'none'} />
          {item.favorite_count}
        </button>
      </div>
      {!edit && error && (
        <p className="error" role="alert">
          {error}
        </p>
      )}
      {edit && (
        <Choose
          token={token}
          onExit={onExit}
          initial={item}
          close={() => setEdit(false)}
          save={(f) => toggle('favorite', f)}
          busy={busy}
          error={error}
        />
      )}
    </>
  )
}

function folders(token: string, signal?: AbortSignal) {
  return request<Result<Folder>>('/me/folders', 'GET', undefined, token, signal)
}
function Choose({
  initial,
  token,
  onExit,
  close,
  save,
  busy,
  error,
}: {
  initial: Summary
  close: () => void
  save: (ids?: string[]) => void
  busy: boolean
  error: string
} & Props) {
  const ref = useRef<HTMLDialogElement>(null)
  const [all, setAll] = useState<Folder[]>()
  const [selected, setSelected] = useState(initial.folder_ids)
  const [message, setMessage] = useState('')
  const [name, setName] = useState('')
  const [creating, setCreating] = useState(false)
  useEffect(() => {
    const dialog = ref.current!
    dialog.showModal()
    const ctrl = new AbortController()
    folders(token, ctrl.signal)
      .then((res) => setAll(res.items))
      .catch((e) => {
        if (!ctrl.signal.aborted) report(e, onExit, setMessage)
      })
    return () => {
      ctrl.abort()
      dialog.close()
    }
  }, [token, onExit])
  async function create() {
    if (!name.trim() || creating) return
    setCreating(true)
    setMessage('')
    try {
      const { id } = await request<{ id: string }>('/me/folders', 'POST', { name }, token)
      setAll([{ id, name: name.trim(), count: 0 }, ...(all || [])])
      setSelected((old) => [...old, id])
      setName('')
    } catch (e) {
      report(e, onExit, setMessage)
    } finally {
      setCreating(false)
    }
  }
  return (
    <dialog className="collection-dialog" ref={ref} onCancel={close} aria-label="选择收藏夹">
      <header>
        <strong>收藏到</strong>
        <button onClick={close} aria-label="关闭">
          <X size={20} />
        </button>
      </header>
      <p>可多选，留空则仅保存到全部收藏。</p>
      <div className="choices">
        {all?.map((f) => (
          <label key={f.id}>
            <input
              type="checkbox"
              checked={selected.includes(f.id)}
              onChange={(e) =>
                setSelected(
                  e.target.checked ? [...selected, f.id] : selected.filter((id) => id !== f.id),
                )
              }
            />
            {f.name}
            <small>{f.count}</small>
          </label>
        ))}
      </div>
      <form
        onSubmit={(e) => {
          e.preventDefault()
          void create()
        }}
      >
        <input
          aria-label="新收藏夹名称"
          placeholder="新收藏夹名称"
          value={name}
          onChange={(e) => setName(e.target.value)}
        />
        <button disabled={!all || !name.trim() || busy || creating} aria-label="创建并选中">
          <FolderPlus size={19} />
        </button>
      </form>
      {(error || message) && (
        <p role="alert" className="error">
          {error || message}
        </p>
      )}
      <footer>
        {initial.favorited && (
          <button disabled={busy || creating} onClick={() => save()}>
            取消收藏
          </button>
        )}
        <button className="cta" disabled={!all || busy || creating} onClick={() => save(selected)}>
          保存收藏
        </button>
      </footer>
    </dialog>
  )
}

export function LibraryNav({
  token,
  onExit,
  section,
  refresh,
}: { section: string; refresh: number } & Props) {
  const [items, setItems] = useState<Folder[]>([])
  const [error, setError] = useState('')
  const [reload, setReload] = useState(0)
  useEffect(() => {
    const ctrl = new AbortController()
    folders(token, ctrl.signal)
      .then((res) => setItems(res.items))
      .catch((e) => {
        if (!ctrl.signal.aborted) report(e, onExit, setError)
      })
    return () => ctrl.abort()
  }, [token, onExit, reload, refresh])
  async function manage(f?: Folder, remove = false) {
    const name = remove ? '' : prompt(f ? '修改收藏夹名称' : '新建收藏夹', f?.name || '')
    if (name === null || (remove && !confirm('删除收藏夹？其中的视频仍在全部收藏里。'))) return
    setError('')
    try {
      const result = await request<{ id: string }>(
        f ? '/me/folders/' + f.id : '/me/folders',
        remove ? 'DELETE' : f ? 'PATCH' : 'POST',
        remove ? undefined : { name },
        token,
      )
      setReload((n) => n + 1)
      if (remove) location.hash = 'library/favorites'
      else if (!f) location.hash = 'library/' + result.id
    } catch (e) {
      report(e, onExit, setError)
    }
  }
  const active = items.find((f) => f.id === section)
  return (
    <>
      <nav className="library-tabs">
        <a href="#library/likes" aria-current={section === 'likes' ? 'page' : undefined}>
          <Heart size={16} />
          点赞
        </a>
        <a href="#library/favorites" aria-current={section === 'favorites' ? 'page' : undefined}>
          <Bookmark size={16} />
          全部收藏
        </a>
        <a href="#library/history" aria-current={section === 'history' ? 'page' : undefined}>
          观看历史
        </a>
        <a href="#library/none" aria-current={section === 'none' ? 'page' : undefined}>
          未归类
        </a>
        {items.map((f) => (
          <a key={f.id} href={'#library/' + f.id} aria-current={section === f.id ? 'page' : undefined}>
            <FolderOpen size={16} />
            {f.name} · {f.count}
          </a>
        ))}
        <button onClick={() => manage()}>
          <FolderPlus size={17} />
          新建收藏夹
        </button>
      </nav>
      {active && (
        <div className="folder-actions">
          <button onClick={() => manage(active)}>
            <Pencil size={15} />
            重命名
          </button>
          <button onClick={() => manage(active, true)}>
            <Trash2 size={15} />
            删除收藏夹
          </button>
        </div>
      )}
      {error && (
        <p role="alert" className="error">
          {error}
        </p>
      )}
    </>
  )
}
export function Unavailable({
  id,
  token,
  onExit,
  liked,
  refresh,
}: { id: string; liked: boolean; refresh: () => void } & Props) {
  const [error, setError] = useState('')
  async function remove() {
    try {
      if (liked) await like(id, false, token)
      else await request('/videos/' + id + '/favorite', 'DELETE', undefined, token)
      refresh()
    } catch (e) {
      report(e, onExit, setError)
    }
  }
  return (
    <article>
      <div className="poster gone">作品暂不可见</div>
      <button className="link" onClick={remove}>
        移除记录
      </button>
      {error && <p className="error">{error}</p>}
    </article>
  )
}
