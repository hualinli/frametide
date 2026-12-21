import { useEffect, useState, type ReactNode } from 'react'
import {
  ArrowLeft,
  ArrowUpFromLine,
  Clapperboard,
  ImagePlus,
  Play,
  RefreshCw,
  Trash2,
} from 'lucide-react'
import { request, ApiError, describe, INVALID_SESSION, type User } from './api'
import { Comments } from './Comments'
import Player from './Player'
import { WatchStats } from './WatchStats'
import { Controls, LibraryNav, Unavailable, useReactions } from './Interactions'
import { SocialProvider, Byline, PublicProfile } from './Social'
import './videos.css'
import { useLimits } from './useLimits'

type Video = {
  comment_count: number
  view_count: number
  position_ms?: number
  unavailable?: boolean
  added_at?: string
  id: string
  version: number
  title: string
  description: string
  author: User
  status: 'published' | 'draft'
  visibility: 'public' | 'private'
  moderation: 'normal' | 'removed'
  cover_url: string
  custom_cover: boolean
  generated_cover: boolean
  width: number
  height: number
  duration_ms: number
  first_public_at?: string
  updated_at: string
}
type Page = { items: Video[]; next_cursor: string }
type Props = {
  token: string
  user: User | null
  route: string
  theme: ReactNode
  dark: boolean
  onExit: (message: string) => void
}
const state = (v: Video) =>
  v.moderation === 'removed'
    ? '已下架'
    : v.status === 'draft'
      ? '草稿'
      : v.visibility === 'private'
        ? '仅自己可见'
        : '公开'
function duration(ms: number) {
  const seconds = Math.ceil(ms / 1000)
  return Math.floor(seconds / 60) + ':' + String(seconds % 60).padStart(2, '0')
}

export default function Videos({ token, user, route, theme, dark, onExit }: Props) {
  const [page, id, origin, position] = route.split('/')
  const feed = page === 'feed'
  const mine = page === 'mine'
  const library = page === 'library'
  const history = library && id === 'history'
  const likes = library && id === 'likes'
  const folderFilter =
    library && !history && !likes && id !== 'favorites' ? '&folder=' + encodeURIComponent(id) : ''
  function reload() {
    setMore('')
    setRefresh((n) => n + 1)
  }
  const editing = page === 'edit'
  const detail = editing || page === 'watch'
  const author = page === 'author'
  const contacts = page === 'followers' || page === 'following'
  const [rows, setRows] = useState<Video[]>([])
  const [cursor, setCursor] = useState('')
  const [busy, setBusy] = useState(true)
  const [error, setError] = useState('')
  const [refresh, setRefresh] = useState(0)
  const [more, setMore] = useState('')
  const path = feed
    ? '/feed/following'
    : history
      ? '/me/history'
      : library
        ? likes
          ? '/me/likes'
          : '/me/favorites'
        : detail
          ? '/videos/' + id
          : mine
            ? '/me/videos'
            : author
              ? '/users/' + id + '/videos'
              : '/videos'
  useEffect(() => {
    const controller = new AbortController()
    const signal = controller.signal
    async function fetchPage() {
      if (contacts) {
        setBusy(false)
        return
      }
      setBusy(true)
      setError('')
      try {
        if ((author || detail) && !/^\d+$/.test(id || '')) throw new Error()
        if (detail) {
          const v = await request<Video>(path, 'GET', undefined, token, signal)
          if (!signal.aborted) setRows([v])
        } else {
          const data = await request<Page>(
            path +
              (feed ? '?limit=20&cursor=' : '?limit=16&cursor=') +
              encodeURIComponent(more) +
              folderFilter,
            'GET',
            undefined,
            feed || mine || library ? token : undefined,
            signal,
          )
          if (signal.aborted) return
          setRows((old) =>
            more ? [...old, ...data.items.filter((v) => !old.some((x) => x.id === v.id))] : data.items,
          )
          setCursor(data.next_cursor)
        }
      } catch (e) {
        if (signal.aborted) return
        if (e instanceof ApiError && e.code === INVALID_SESSION) onExit(e.message)
        else setError(describe(e))
      } finally {
        if (!signal.aborted) setBusy(false)
      }
    }
    void fetchPage()
    return () => controller.abort()
  }, [path, detail, more, refresh, token, mine, author, id])
  const video = rows[0]
  const available = rows.filter((r) => !r.unavailable)
  const ids = available
    .filter((v) => v.status === 'published' && v.visibility === 'public' && v.moderation === 'normal')
    .map((v) => v.id)
    .join(',')
  const reactions = useReactions(ids, token, onExit, refresh)
  function controls(id: string) {
    const item = reactions.items[id]
    return (
      item && (
        <Controls
          key={id + '-' + refresh}
          token={token}
          initial={item}
          onExit={onExit}
          changed={library ? reload : undefined}
        />
      )
    )
  }
  const authors = [...new Set(available.map((r) => r.author.id))].slice(-100).join(',')
  const back =
    origin === 'history' ? '#library/history' : editing ? '#mine' : origin === 'feed' ? '#feed' : '#home'
  const link = (videoId: string) =>
    history
      ? '#watch/' + videoId + '/history/' + (rows.find((r) => r.id === videoId)?.position_ms || 0)
      : mine
        ? '#edit/' + videoId
        : '#watch/' + videoId + (feed ? '/feed' : '')
  return (
    <main className={'layout gallery' + (dark ? ' dark' : '')}>
      <header className="studio-bar">
        <div>
          <a className="brand" href="#home">
            <img src="/mark.svg" alt="" />
            <span>FrameTide</span>
          </a>
          <a
            href="#home"
            aria-current={!library && !mine && !detail && !author && !contacts ? 'page' : undefined}
          >
            发现
          </a>
          {user && (
            <a href="#mine" aria-current={mine ? 'page' : undefined}>
              我的作品
            </a>
          )}
          {user && (
            <a href={'#author/' + user.id} className="my-page">
              我的主页
            </a>
          )}
          {user && (
            <a
              className="library-link"
              href="#library/favorites"
              aria-current={library ? 'page' : undefined}
            >
              我的记录
            </a>
          )}
          {theme}
          <a href={user ? '#studio' : '#login'} className="cta">
            <ArrowUpFromLine size={17} />
            {user ? '创作中心' : '登录'}
          </a>
        </div>
      </header>
      <section className="shelf">
        <SocialProvider
          user={user}
          token={token}
          authors={authors}
          onExit={onExit}
          onUnfollow={
            feed
              ? () => {
                  setRows([])
                  setCursor('')
                  reload()
                }
              : undefined
          }
        >
          {(detail || author || contacts) && (
            <a className="return" href={back}>
              <ArrowLeft size={17} />
              {origin === 'history'
                ? '观看历史'
                : editing
                  ? '我的作品'
                  : origin === 'feed'
                    ? '关注动态'
                    : '发现'}
            </a>
          )}
          {(author || contacts) && <PublicProfile id={id} page={page} />}
          {library && <LibraryNav token={token} onExit={onExit} section={id} refresh={refresh} />}
          {reactions.error && <p className="error">{reactions.error}</p>}
          {error && (
            <p role="alert" className="error">
              {error} <button onClick={() => setRefresh(refresh + 1)}>重试</button>
            </p>
          )}
          {detail && video && !error && (
            <article className="viewer">
              {video.moderation === 'normal' ? (
                <Player
                  id={video.id}
                  token={token}
                  poster={video.cover_url}
                  resumeAt={
                    origin === 'history' && /^\d+$/.test(position || '') ? Number(position) / 1000 : 0
                  }
                  report={!editing && video.status === 'published' && video.visibility === 'public'}
                />
              ) : (
                <p>作品已下架，无法播放。</p>
              )}
              {editing && video.author.id === user?.id ? (
                <Editor initial={video} token={token} onExit={onExit} />
              ) : (
                <div className="story">
                  <h1>{video.title || '未命名草稿'}</h1>
                  <Byline author={video.author} />
                  <p>{video.description}</p>
                  {controls(video.id)}
                  {video.status === 'published' && video.visibility === 'public' && (
                    <Comments
                      key={video.id}
                      id={video.id}
                      count={video.comment_count}
                      token={token}
                      onExit={onExit}
                    />
                  )}
                  <small>
                    {video.width} × {video.height} · {duration(video.duration_ms)} · {video.view_count}{' '}
                    次播放
                  </small>
                  {video.author.id === user?.id && (
                    <a className="link" href={'#edit/' + video.id}>
                      编辑作品
                    </a>
                  )}
                </div>
              )}
            </article>
          )}
          {!detail && !contacts && (
            <>
              <div className="section-title">
                {!library && !mine && !author ? (
                  <nav className="feed-tabs" aria-label="视频动态">
                    <a href="#shorts">短视频</a>
                    <a href="#home" aria-current={!feed ? 'page' : undefined}>
                      最新发布
                    </a>
                    <a href="#feed" aria-current={feed ? 'page' : undefined}>
                      关注
                    </a>
                  </nav>
                ) : (
                  <h1>
                    {history
                      ? '观看历史'
                      : library
                        ? likes
                          ? '我的点赞'
                          : '我的收藏'
                        : mine
                          ? '我的作品'
                          : '公开作品'}
                  </h1>
                )}
                <button
                  aria-label="刷新"
                  onClick={() => {
                    setMore('')
                    setRefresh(refresh + 1)
                  }}
                  disabled={busy}
                >
                  <RefreshCw size={19} className={busy ? 'spin' : ''} />
                </button>
              </div>
              <div className="cards">
                {rows.map((v) =>
                  v.unavailable ? (
                    <Unavailable
                      key={v.id}
                      id={v.id}
                      liked={likes}
                      token={token}
                      onExit={onExit}
                      refresh={reload}
                    />
                  ) : (
                    <article key={v.id}>
                      <a className="poster" href={link(v.id)}>
                        {v.cover_url ? (
                          <img loading="lazy" src={v.cover_url} alt="" />
                        ) : (
                          <Clapperboard size={42} />
                        )}
                        {mine && <span>{state(v)}</span>}
                        <small>
                          <Play size={12} fill="currentColor" />
                          {duration(v.duration_ms)}
                        </small>
                      </a>
                      <a className="headline" href={link(v.id)}>
                        {v.title || '未命名草稿'}
                      </a>
                      {history && (
                        <>
                          <progress
                            className="history-progress"
                            aria-label="观看进度"
                            value={v.position_ms || 0}
                            max={v.duration_ms}
                          />
                          <span className="resume-text">
                            {(v.position_ms || 0) >= v.duration_ms - 500
                              ? '已看完'
                              : '续播 · ' + duration(Math.floor((v.position_ms || 0) / 1000) * 1000)}
                          </span>
                        </>
                      )}
                      <Byline author={v.author} />
                      {controls(v.id)}
                      {v.status === 'published' &&
                        v.visibility === 'public' &&
                        v.moderation === 'normal' && (
                          <Comments id={v.id} count={v.comment_count} token={token} onExit={onExit} />
                        )}
                      <time>
                        {v.view_count} 次播放 ·
                        {new Date(
                          v.added_at ?? (mine ? v.updated_at : v.first_public_at!),
                        ).toLocaleDateString('zh-CN')}
                      </time>
                    </article>
                  ),
                )}
              </div>
              {cursor && !busy && !error && (
                <button className="more" onClick={() => setMore(cursor)}>
                  加载更多
                </button>
              )}
              {!video && !busy && !error && !cursor && (
                <div className="first-film">
                  <h2>
                    {feed
                      ? '关注的作者还没有公开作品'
                      : library
                        ? history
                          ? '还没有观看记录'
                          : likes
                            ? '还没有点赞的作品'
                            : '这里还没有收藏'
                        : mine
                          ? '还没有作品'
                          : '还没有公开作品'}
                  </h2>
                  {feed || library ? (
                    <a className="cta" href="#home">
                      去发现作品
                    </a>
                  ) : (
                    !author && (
                      <a className="cta" href={user ? '#studio' : '#login'}>
                        <ArrowUpFromLine size={18} />
                        上传第一条视频
                      </a>
                    )
                  )}
                </div>
              )}
            </>
          )}
          {busy && <p role="status">正在加载…</p>}
        </SocialProvider>
      </section>
    </main>
  )
}

function Editor({ initial, token, onExit }: { initial: Video; token: string; onExit: Props['onExit'] }) {
  const limits = useLimits()
  const [v, setVideo] = useState(initial)
  const [title, setTitle] = useState(v.title)
  const [description, setDescription] = useState(v.description)
  const [visibility, setVisibility] = useState<'public' | 'private'>(v.visibility)
  const [pending, setPending] = useState(false)
  const [message, setMessage] = useState('')
  const [error, setError] = useState('')
  const path = '/videos/' + v.id
  const draft = v.status === 'draft'
  const dirty = title !== v.title || description !== v.description
  useEffect(() => {
    if (v.generated_cover || pending) return
    const abort = new AbortController()
    const timer = setInterval(async () => {
      try {
        const fresh = await request<Video>(path, 'GET', undefined, token, abort.signal)
        if (
          !abort.signal.aborted &&
          fresh.generated_cover &&
          fresh.version === v.version + 1 &&
          fresh.title === v.title &&
          fresh.description === v.description &&
          fresh.status === v.status &&
          fresh.visibility === v.visibility
        )
          setVideo(fresh)
      } catch {
        /* Manual writes always recheck authorization and the version. */
      }
    }, 4000)
    return () => {
      clearInterval(timer)
      abort.abort()
    }
  }, [path, token, v, pending])
  async function change(
    action: 'save' | 'publish' | 'visibility' | 'delete' | 'cover' | 'restore',
    file?: File,
  ) {
    if (pending) return
    if (action === 'delete' && !confirm('永久删除这份作品和关联素材？删除后无法恢复。')) return
    setPending(true)
    setError('')
    setMessage('')
    try {
      const version = v.version
      const text = { version, title, description }
      if (action === 'cover') {
        if (!file || file.size > limits.cover_mb * 1_000_000) {
          setError('请使用 ' + limits.cover_mb + ' MB 以内的图片。')
          return
        }
        await request(path + '/cover?version=' + version, 'PUT', file, token)
      } else if (action === 'restore') await request(path + '/cover', 'DELETE', { version }, token)
      else if (action === 'delete') {
        await request(path, 'DELETE', { version }, token)
        location.hash = 'mine'
        return
      } else if (action === 'publish')
        await request(path + '/publish', 'POST', { ...text, visibility }, token)
      else if (action === 'visibility')
        await request(path + '/visibility', 'PATCH', { version, visibility }, token)
      else await request(path, 'PATCH', text, token)
      const updated = await request<Video>(path, 'GET', undefined, token)
      setVideo(updated)
      if (action === 'save' || action === 'publish') {
        setTitle(updated.title)
        setDescription(updated.description)
      }
      setMessage(
        action === 'publish'
          ? '发布成功'
          : action === 'cover' || action === 'restore'
            ? '封面已更新'
            : action === 'visibility'
              ? '可见性已更新'
              : '已保存',
      )
    } catch (e) {
      if (e instanceof ApiError && e.code === INVALID_SESSION) onExit(e.message)
      else setError(describe(e))
    } finally {
      setPending(false)
    }
  }
  return (
    <fieldset disabled={pending} className="editor">
      <h1>{draft ? '编辑草稿' : '管理作品'}</h1>
      <div className="artwork">
        {v.cover_url && <img src={v.cover_url} alt="当前封面" />}
        <div>
          <strong>
            {v.custom_cover
              ? '自定义封面'
              : v.generated_cover
                ? '自动封面'
                : '等待自动截帧，可先上传封面'}
          </strong>
          <label className="pick">
            <ImagePlus size={17} />
            选择封面
            <input
              type="file"
              accept="image/jpeg,image/png,image/webp"
              onChange={(e) => {
                const f = e.target.files?.[0]
                if (f) void change('cover', f)
                e.target.value = ''
              }}
            />
          </label>
          {v.custom_cover && v.generated_cover && (
            <button className="link" onClick={() => change('restore')}>
              恢复默认
            </button>
          )}
        </div>
      </div>
      <label>
        标题 <small>{Array.from(title).length}/100</small>
        <input
          value={title}
          placeholder="为你的作品起个名字"
          onChange={(e) => setTitle(e.target.value)}
        />
      </label>
      <label>
        简介 <small>{Array.from(description).length}/2000</small>
        <textarea value={description} rows={4} onChange={(e) => setDescription(e.target.value)} />
      </label>
      <label>
        可见范围
        <select
          value={visibility}
          disabled={v.moderation !== 'normal'}
          onChange={(e) => setVisibility(e.target.value as typeof visibility)}
        >
          <option value="private">仅自己可见</option>
          <option value="public">公开</option>
        </select>
      </label>
      {error && (
        <p className="error" role="alert">
          {error} <button onClick={() => location.reload()}>重新加载</button>
        </p>
      )}
      {message && <p role="status">{message}</p>}
      <div className="commands">
        <button
          className="remove"
          title="永久删除"
          aria-label="删除作品"
          onClick={() => change('delete')}
        >
          <Trash2 size={18} />
        </button>
        <button disabled={!dirty} onClick={() => change('save')}>
          {draft ? '保存草稿' : '保存资料'}
        </button>
        {draft ? (
          <button
            className="cta"
            disabled={!title.trim() || !v.cover_url}
            onClick={() => change('publish')}
          >
            {visibility === 'private' ? '私密发布' : '公开发布'}
          </button>
        ) : (
          <button
            className="cta"
            disabled={visibility === v.visibility || v.moderation !== 'normal'}
            onClick={() => change('visibility')}
          >
            更新可见性
          </button>
        )}
      </div>
      {!draft && <WatchStats id={v.id} token={token} />}
    </fieldset>
  )
}
