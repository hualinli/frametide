import { useEffect, useState, type FormEvent } from 'react'
import { ArrowRight, Check, Eye, EyeOff, LoaderCircle, LockKeyhole, LogOut, Moon, Pencil, Sun, UserRound, Copy } from 'lucide-react'
import { api, ApiError, describe, INVALID_SESSION, type User } from './api'
import Studio from './Studio'
import Videos from './Videos'
import Shorts from './Shorts'

const SESSION = 'frametide.session'
const REMEMBERED = 'frametide.username'
const THEME = 'frametide.theme'
const nameHelp = '1–32 个字母、数字或下划线，支持中文。'

function validName(value: string) {
  return /^[\p{L}\p{N}_]{1,32}$/u.test(value.trim().normalize('NFC'))
}

function AuthForm({ onLogin, notice }: {
  onLogin: (user: User, token: string) => void
  notice: string
}) {
  const [registering, setRegistering] = useState(false)
  const [name, setName] = useState(() => localStorage.getItem(REMEMBERED) || '')
  const [remember, setRemember] = useState(() => !!localStorage.getItem(REMEMBERED))
  const [password, setPassword] = useState('')
  const [visible, setVisible] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState(notice)

  function switchMode() {
    setRegistering(!registering)
    setError('')
    setPassword('')
    setVisible(false)
  }

  async function submit(e: FormEvent) {
    e.preventDefault()
    if (busy) return
    if (!validName(name)) return setError('用户名需为 ' + nameHelp)
    const length = Array.from(password).length
    if (registering && (!password.trim() || length < 8 || length > 128)) {
      return setError('密码需为 8–128 个字符，不能全是空白。')
    }
    setError('')
    setBusy(true)
    const credentials = { username: name.trim(), password }
    let created = false
    try {
      if (registering) {
        await api.register(credentials)
        created = true
      }
      const { user, token } = await api.login(credentials)
      if (remember) localStorage.setItem(REMEMBERED, user.username)
      else localStorage.removeItem(REMEMBERED)
      onLogin(user, token)
    } catch (err) {
      if (created) {
        setRegistering(false)
        setPassword('')
        setVisible(false)
        setError('账号已创建，请重新登录。' + describe(err))
      } else setError(describe(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="panel" aria-labelledby="heading">
      <h1 id="heading">{registering ? '创建账号' : '欢迎回来'}</h1>
      <p className="intro">{registering ? '加入 FrameTide，注册后将自动登录' : '登录你的 FrameTide 账号'}</p>
      <form onSubmit={submit} onChange={() => setError('')}>
        <label htmlFor="username">用户名</label>
        <div className="field">
          <UserRound />
          <input id="username" name="username" autoComplete="username" autoCapitalize="none"
            spellCheck={false} placeholder={registering ? '设置用户名' : '请输入用户名'} required
            value={name} onChange={e => setName(e.target.value)} disabled={busy} />
        </div>
        {registering && <p className="hint">{nameHelp}</p>}
        <label htmlFor="password">密码</label>
        <div className="field">
          <LockKeyhole />
          <input id="password" name="password" required type={visible ? 'text' : 'password'}
            autoComplete={registering ? 'new-password' : 'current-password'}
            placeholder={registering ? '设置 8–128 位密码' : '请输入密码'}
            disabled={busy} value={password} onChange={e => setPassword(e.target.value)} />
          <button type="button" className="icon" aria-label={visible ? '隐藏密码' : '显示密码'}
            onClick={() => setVisible(!visible)}>{visible ? <EyeOff /> : <Eye />}</button>
        </div>
        <label className="remember">
          <input type="checkbox" checked={remember} disabled={busy} onChange={e => {
            setRemember(e.target.checked)
            if (!e.target.checked) localStorage.removeItem(REMEMBERED)
          }} />
          <span className="box"><Check size={13} strokeWidth={3} /></span>记住用户名
        </label>
        {error && <p className="error" role="alert">{error}</p>}
        <button className="primary" aria-busy={busy} aria-label={registering ? '注册并登录' : '登录'} disabled={busy}>
          {busy ? <LoaderCircle className="spin" /> : <>{registering ? '注册并登录' : '登录'}<ArrowRight /></>}
        </button>
      </form>
      <p className="switch">{registering ? '已有账号？' : '还没有账号？'}
        <button className="link" onClick={switchMode} disabled={busy}>{registering ? '返回登录' : '立即注册'}</button>
      </p>
    </section>
  )
}

function Profile({ user, token, onChange, onExit }: {
  user: User
  token: string
  onChange: (value: User) => void
  onExit: (message: string) => void
}) {
  const [draft, setDraft] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [message, setMessage] = useState('')

  async function run(action: () => Promise<void>) {
    setError('')
    setMessage('')
    setBusy(true)
    try { await action() } catch (err) {
      if (err instanceof ApiError && err.code === INVALID_SESSION) onExit(err.message)
      else setError(describe(err))
    } finally { setBusy(false) }
  }

  async function rename(e: FormEvent) {
    e.preventDefault()
    if (draft === null || busy) return
    if (!validName(draft)) return setError('用户名需为 ' + nameHelp)
    await run(async () => {
      const { user: updated } = await api.rename(token, draft.trim())
      if (localStorage.getItem(REMEMBERED) === user.username) localStorage.setItem(REMEMBERED, updated.username)
      onChange(updated)
      setDraft(null)
      setMessage('用户名已更新，下次请使用新用户名登录。')
    })
  }

  function edit(value: string | null) {
    setDraft(value)
    setError('')
    setMessage('')
  }

  return (
    <section className="panel account" aria-labelledby="account-heading">
      <div className="avatar">{Array.from(user.username)[0]}</div>
      <h1 id="account-heading">我的账号</h1>
      <a className="link" href={'#author/'+user.id}>我的主页与资料</a>
      <div className="details">
        {draft === null ? (
          <div className="row">
            <div><small>用户名</small><strong>{user.username}</strong></div>
            <button className="link" onClick={() => edit(user.username)} disabled={busy}><Pencil size={16}/>修改</button>
          </div>
        ) : (
          <form onSubmit={rename}>
            <label htmlFor="new-name">新用户名</label>
            <div className="field">
              <UserRound />
              <input autoFocus id="new-name" value={draft} onChange={e => edit(e.target.value)}
                required disabled={busy} onKeyDown={e => { if (e.key === 'Escape') edit(null) }} />
            </div>
            <p className="hint">{nameHelp}</p>
            <div className="actions">
              <button type="button" className="secondary" disabled={busy} onClick={() => edit(null)}>取消</button>
              <button className="primary" disabled={busy || draft.trim() === user.username}>保存修改</button>
            </div>
          </form>
        )}
        <div className="row">
          <div><small>用户 ID</small><code>{user.id}</code></div>
          <button className="icon" aria-label="复制用户 ID" onClick={async () => {
            setError('')
            try { await navigator.clipboard.writeText(user.id); setMessage('已复制用户 ID') }
            catch { setMessage('请选中用户 ID 手动复制。') }
          }}><Copy size={18} /></button>
        </div>
      </div>
      {message && <p className="hint" role="status">{message}</p>}
      {error && <p className="error" role="alert">{error}</p>}
      {draft === null && <button className="secondary exit" disabled={busy}
        onClick={() => run(async () => { await api.logout(token); onExit('') })}><LogOut size={18}/>退出登录</button>}
    </section>
  )
}

export default function App() {
  const [route,setRoute]=useState(()=>location.hash.slice(1))
 useEffect(()=>{
 const change=()=>{setRoute(location.hash.slice(1));window.scrollTo(0,0)}
 window.addEventListener('hashchange',change)
 return ()=>window.removeEventListener('hashchange',change)
 },[])
 const [dark, setDark] = useState(() => localStorage.getItem(THEME) === 'dark')
  const [token, setToken] = useState(() => sessionStorage.getItem(SESSION) || '')
  const [user, setUser] = useState<User | null>(null)
  const [notice, setNotice] = useState('')
  const [retry, setRetry] = useState(0)

  function exit(message: string) {
    sessionStorage.removeItem(SESSION)
    setToken('')
    setUser(null)
    setNotice(message)
 location.hash='login'
  }

  useEffect(() => {
    if (!token || user) return
    const controller = new AbortController()
    api.me(token, controller.signal).then(result => {
      if (!controller.signal.aborted) setUser(result.user)
    }).catch(err => {
      if (controller.signal.aborted) return
      if (err instanceof ApiError && err.code === INVALID_SESSION) exit(err.message)
      else setNotice(describe(err))
    })
    return () => controller.abort()
  }, [token, user, retry])

  useEffect(() => {
    document.title = (route==='feed'?'关注动态':route==='studio'?'创作中心':route==='mine'?'我的作品':route==='login'?'账号登录与注册':'短视频') + ' · 帧潮 FrameTide'
  }, [route])

  const themeLabel = dark ? '切换到浅色模式' : '切换到深色模式'
  const themeButton = (<button className="theme icon" title={themeLabel} aria-label={themeLabel} onClick={() => {
          localStorage.setItem(THEME, dark ? 'light' : 'dark')
          setDark(!dark)
        }}>{dark ? <Sun size={20}/> : <Moon size={20}/>}</button>)
  if(!route||route==='shorts'){
    return <Shorts key={user?.id||'guest'} token={token} user={user} onExit={exit}/>
  }
  const needsLogin=route==='feed'||route==='studio'||route==='mine'||route.startsWith('library/')||route.startsWith('edit/')
 if (route!=='login'&&route!=='studio'&&(!needsLogin||user)) {
 return <Videos key={route+user?.id} token={token} user={user} dark={dark} route={route} theme={themeButton} onExit={exit}/>
 }
 if (user && token) {
    return <Studio user={user} token={token} dark={dark} themeButton={themeButton} onExit={exit}>
      <Profile user={user} token={token} onChange={setUser} onExit={exit} />
    </Studio>
  }
  return (
    <main className={dark ? 'layout dark' : 'layout'}>
      <aside className="scene" aria-label="帧潮">
        <div className="brand"><img src="/mark.svg" alt="" />FrameTide</div>
        <div className="caption">
          <div className="eyebrow"><span/> 帧潮短视频</div>
          <p>每一帧，都有回响。</p>
        </div>
      </aside>
      <div className="content">
        {themeButton}
        {!token ? <AuthForm notice={notice} onLogin={(next, value) => {
          sessionStorage.setItem(SESSION, value)
          setToken(value)
          setUser(next)
 if(!needsLogin) location.hash='studio'
          setNotice('')
        }} /> : (
          <div className="panel" role="status">
            {notice ? <><p>{notice}</p><button className="primary" onClick={() => {
              setNotice('')
              setRetry(retry + 1)
            }}>重试</button></> : <LoaderCircle className="spin" aria-label="正在恢复登录" />}
          </div>
        )}
        <footer><a className="link" href="#home">浏览公开视频</a></footer>
      </div>
    </main>
  )
}
