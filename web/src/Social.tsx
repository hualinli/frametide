import { createContext, useContext, useState, useEffect, useCallback, type ReactNode } from 'react'
import { Camera, UserPlus, Check, ArrowLeftRight, Pencil, X } from 'lucide-react'
import { request, describe, ApiError, INVALID_SESSION, type User } from './api'
import './social.css'

type Person = User & {
  nickname: string
  bio: string
  avatar_url: string
  following: boolean
  followed_by: boolean
}
type Stats = {
  received_like_count: number
  following_count: number
  follower_count: number
  video_count: number
}
type Profile = { user: Person; stats: Stats }
type List = { items: Person[]; next_cursor: string }
type Props = { user: User | null; token: string; onExit: (message: string) => void }
type Social = Props & {
  people: Record<string, Person>
  pending: string[]
  toggle: (p: Person) => void
  update: (people: Person[]) => void
  revision: number
  report: (err: unknown) => void
}
const SocialContext = createContext<Social | null>(null)
const useSocial = () => useContext(SocialContext)!

export function SocialProvider({
  user,
  token,
  onExit,
  children,
  authors,
  onUnfollow,
}: { onUnfollow?: () => void; children: ReactNode; authors: string } & Props) {
  const [people, setPeople] = useState<Record<string, Person>>({})
  const [pending, setPending] = useState<string[]>([])
  const [error, setError] = useState('')
  const [revision, setRevision] = useState(0)
  const update = useCallback((users: Person[]) => {
    setPeople((old) => ({ ...old, ...Object.fromEntries(users.map((u) => [u.id, u])) }))
  }, [])
  const report = useCallback(
    (err: unknown) => {
      if (err instanceof ApiError && err.code === INVALID_SESSION) onExit(err.message)
      else setError(describe(err))
    },
    [onExit],
  )
  useEffect(() => {
    if (!authors) return
    const ctrl = new AbortController()
    request<List>('/relationships?ids=' + authors, 'GET', undefined, token, ctrl.signal)
      .then((data) => {
        if (!ctrl.signal.aborted) update(data.items)
      })
      .catch((e) => {
        if (!ctrl.signal.aborted) report(e)
      })
    return () => ctrl.abort()
  }, [authors, token, update, report, revision])
  async function toggle(p: Person) {
    if (!user) {
      location.hash = 'login'
      return
    }
    if (pending.includes(p.id)) return
    setPending((old) => [...old, p.id])
    setError('')
    try {
      const data = await request<{ following: boolean }>(
        '/users/' + p.id + '/follow',
        p.following ? 'DELETE' : 'PUT',
        undefined,
        token,
      )
      update([{ ...p, following: data.following }])
      setRevision((n) => n + 1)
      if (!data.following) onUnfollow?.()
    } catch (e) {
      report(e)
    } finally {
      setPending((old) => old.filter((id) => id !== p.id))
    }
  }
  return (
    <SocialContext.Provider
      value={{ user, token, onExit, people, pending, toggle, update, revision, report }}
    >
      {error && (
        <p className="social-alert" role="alert">
          {error}
          <button onClick={() => setError('')} aria-label="关闭">
            <X size={14} />
          </button>
        </p>
      )}
      {children}
    </SocialContext.Provider>
  )
}

function Face({ person }: { person: Person }) {
  return (
    <span className="face">
      {person.avatar_url ? (
        <img src={person.avatar_url} alt="" />
      ) : (
        Array.from(person.nickname || person.username)[0]
      )}
    </span>
  )
}
function Follow({ person }: { person: Person }) {
  const { user, pending, toggle } = useSocial()
  if (person.id === user?.id) return null
  const label = person.following
    ? person.followed_by
      ? '互相关注'
      : '已关注'
    : person.followed_by
      ? '回关'
      : '关注'
  const Icon = person.following ? (person.followed_by ? ArrowLeftRight : Check) : UserPlus
  return (
    <button
      className={'follow-btn' + (person.following ? ' active' : '')}
      title={person.following ? '取消关注' : label}
      onClick={() => toggle(person)}
      disabled={pending.includes(person.id)}
    >
      <Icon size={15} />
      {label}
    </button>
  )
}
export function Byline({ author }: { author: User }) {
  const { people } = useSocial()
  const p = people[author.id]
  return (
    <div className="byline">
      <a href={'#author/' + author.id}>
        {p && <Face person={p} />}
        <span>{p?.nickname || '@' + author.username}</span>
      </a>
      {p && <Follow person={p} />}
    </div>
  )
}

function EditProfile({
  initial,
  refresh,
  close,
}: {
  initial: Person
  refresh: () => void
  close: () => void
}) {
  const { token, report } = useSocial()
  const [nickname, setName] = useState(initial.nickname)
  const [bio, setBio] = useState(initial.bio)
  const [file, setFile] = useState<File>()
  const [preview, setPreview] = useState('')
  const [saving, setSaving] = useState(false)
  const [error, setError] = useState('')
  useEffect(() => {
    if (!file) return
    const url = URL.createObjectURL(file)
    setPreview(url)
    return () => URL.revokeObjectURL(url)
  }, [file])
  async function save() {
    if (saving) return
    if (Array.from(nickname.trim()).length > 32 || Array.from(bio.trim()).length > 200) {
      setError('昵称最多 32 字，简介最多 200 字。')
      return
    }
    setSaving(true)
    setError('')
    let uploaded = false
    try {
      if (file) {
        await request('/me/avatar', 'PUT', file, token)
        uploaded = true
      }
      await request('/me/profile', 'PATCH', { nickname, bio }, token)
      refresh()
      close()
    } catch (e) {
      if (uploaded) {
        refresh()
        setFile(undefined)
        setPreview('')
      }
      if (e instanceof ApiError && e.code === INVALID_SESSION) report(e)
      else setError((uploaded ? '头像已更新，资料保存失败。' : '') + describe(e))
    } finally {
      setSaving(false)
    }
  }
  return (
    <fieldset className="profile-edit" disabled={saving}>
      <legend>编辑资料</legend>
      <label className="portrait">
        <Face person={{ ...initial, avatar_url: preview || initial.avatar_url }} />
        <span>
          <Camera size={16} /> 更换头像
        </span>
        <input
          type="file"
          aria-label="更换头像"
          accept="image/png,image/jpeg,image/webp"
          onChange={(e) => {
            const f = e.target.files?.[0]
            e.target.value = ''
            if (!f) return
            if (f.size > 5_000_000) {
              setError('请选择 5 MB 以内的图片。')
              return
            }
            setError('')
            setFile(f)
          }}
        />
      </label>
      <label>
        昵称 <small>{Array.from(nickname).length}/32</small>
        <input
          placeholder={initial.username}
          value={nickname}
          onChange={(e) => setName(e.target.value)}
        />
      </label>
      <label>
        个人简介 <small>{Array.from(bio).length}/200</small>
        <textarea
          rows={3}
          value={bio}
          placeholder="介绍一下自己"
          onChange={(e) => setBio(e.target.value)}
        />
      </label>
      {error && (
        <p role="alert" className="error">
          {error}
        </p>
      )}
      <div>
        <button onClick={close}>取消</button>
        <button className="cta" onClick={save}>
          {saving ? '保存中…' : '保存资料'}
        </button>
      </div>
    </fieldset>
  )
}

export function PublicProfile({ id, page }: { id: string; page: string }) {
  const { token, user, people, update, revision, report } = useSocial()
  const [profile, setProfile] = useState<Profile>()
  const [editing, setEditing] = useState(false)
  const [retry, setRetry] = useState(0)
  const [error, setError] = useState('')
  const refresh = () => setRetry((n) => n + 1)
  useEffect(() => {
    const ctrl = new AbortController()
    setError('')
    if (!/^\d+$/.test(id || '')) {
      setError('用户不存在。')
      return
    }
    request<Profile>('/users/' + id + '/profile', 'GET', undefined, token, ctrl.signal)
      .then((data) => {
        if (!ctrl.signal.aborted) {
          setProfile(data)
          update([data.user])
        }
      })
      .catch((e) => {
        if (ctrl.signal.aborted) return
        if (e instanceof ApiError && e.code === INVALID_SESSION) report(e)
        else setError(describe(e))
      })
    return () => ctrl.abort()
  }, [id, token, retry, revision, report, update])
  if (error)
    return (
      <p className="error">
        {error} <button onClick={refresh}>重试</button>
      </p>
    )
  if (!profile) return <p role="status">正在加载主页…</p>
  const p = people[id] || profile.user
  const stats = profile.stats
  return (
    <>
      <section className="social-profile">
        <Face person={p} />
        <div>
          <h1>{p.nickname || p.username}</h1>
          <small>
            @{p.username} · 获赞 {stats.received_like_count}
          </small>
          {p.bio && <p>{p.bio}</p>}
        </div>
        {user?.id === id ? (
          <button className="follow-btn active" onClick={() => setEditing(!editing)}>
            <Pencil size={15} />
            编辑资料
          </button>
        ) : (
          <Follow person={p} />
        )}
      </section>
      {editing && <EditProfile initial={p} refresh={refresh} close={() => setEditing(false)} />}
      <nav className="profile-nav">
        {(
          [
            ['author', '作品', stats.video_count],
            ['following', '关注', stats.following_count],
            ['followers', '粉丝', stats.follower_count],
          ] as const
        ).map(([key, label, count]) => (
          <a key={key} aria-current={key === page ? 'page' : undefined} href={'#' + key + '/' + id}>
            {label} <strong>{count}</strong>
          </a>
        ))}
      </nav>
      {page !== 'author' && <Contacts id={id} page={page} />}
    </>
  )
}

function Contacts({ id, page }: { id: string; page: string }) {
  const { token, people, update, revision, report } = useSocial()
  const [rows, setRows] = useState<Person[]>([])
  const [before, setBefore] = useState('')
  const [next, setNext] = useState('')
  const [busy, setBusy] = useState(true)
  const [failed, setFailed] = useState(false)
  const [retry, setRetry] = useState(0)
  useEffect(() => {
    const controller = new AbortController()
    const signal = controller.signal
    setBusy(true)
    setFailed(false)
    request<List>('/users/' + id + '/' + page + '?cursor=' + before, 'GET', undefined, token, signal)
      .then((data) => {
        if (signal.aborted) return
        update(data.items)
        setRows((prev) =>
          before
            ? [...prev, ...data.items.filter((p) => !prev.some((old) => old.id === p.id))]
            : data.items,
        )
        setNext(data.next_cursor)
      })
      .catch((e) => {
        if (!signal.aborted) {
          report(e)
          setFailed(true)
        }
      })
      .finally(() => {
        if (!signal.aborted) setBusy(false)
      })
    return () => controller.abort()
  }, [id, page, before, token, update, retry, report])
  const { user } = useSocial()
  useEffect(() => {
    if (user?.id === id && page === 'following') {
      setBefore('')
      setRetry((n) => n + 1)
    }
  }, [revision, id, page, user?.id])
  return (
    <section className="contacts">
      {rows.map((row) => {
        const p = people[row.id] || row
        return (
          <article key={p.id}>
            <a href={'#author/' + p.id}>
              <Face person={p} />
              <div>
                <strong>{p.nickname || p.username}</strong>
                <small>@{p.username}</small>
                {p.bio && <p>{p.bio}</p>}
              </div>
            </a>
            <Follow person={p} />
          </article>
        )
      })}
      {busy ? (
        <p>正在加载…</p>
      ) : failed ? (
        <button onClick={() => setRetry(retry + 1)}>重试</button>
      ) : next ? (
        <button className="more" onClick={() => setBefore(next)}>
          加载更多
        </button>
      ) : (
        !rows.length && <p>{page === 'following' ? '还没有关注任何人' : '还没有粉丝'}</p>
      )}
    </section>
  )
}
