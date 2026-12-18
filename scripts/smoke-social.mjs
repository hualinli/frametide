// Development only. Leaves three test accounts.
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'

const base = (process.env.BASE_URL || 'http://127.0.0.1:8080') + '/api/v1'
async function call(path, account, method = 'GET', data, status = 200) {
  const headers = {}
  if (account) headers.Authorization = 'Bearer ' + account.token
  const raw = Buffer.isBuffer(data)
  if (data) headers['Content-Type'] = raw ? 'application/octet-stream' : 'application/json'
  const r = await fetch(base + path, {
    method,
    headers,
    body: raw ? data : JSON.stringify(data),
    signal: AbortSignal.timeout(8000),
  })
  const result = await r.json()
  assert.equal(r.status, status, path + ' ' + result.code)
  assert.equal(result.code === 0, r.ok)
  return result.data
}
async function signup() {
  const credentials = { username: 'social_' + randomUUID().slice(0, 8), password: randomUUID() }
  await call('/auth/register', null, 'POST', credentials, 201)
  const { token, user } = await call('/auth/login', null, 'POST', credentials)
  return { token, id: user.id, path: '/users/' + user.id }
}
const [a, b, c] = await Promise.all([signup(), signup(), signup()])
const profile = (u, viewer) => call(u.path + '/profile', viewer)
const follow = (from, to) => call(to.path + '/follow', from, 'PUT')
const remove = (from, to) => call(to.path + '/follow', from, 'DELETE')
try {
  await call(a.path + '/follow', null, 'PUT', undefined, 401)
  await call(a.path + '/follow', a, 'PUT', undefined, 400)
  await call('/users/1/follow', a, 'PUT', undefined, 404)
  await call('/me/avatar', a, 'PUT', Buffer.from('bad'), 400)
  const png = Buffer.from(
    'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=',
    'base64',
  )
  await Promise.all([
    call('/me/profile', a, 'PATCH', { nickname: '潮汐', bio: '测试' }),
    call('/me/avatar', a, 'PUT', png),
  ])
  const { user } = await profile(a)
  assert.equal(user.nickname, '潮汐')
  assert.equal(user.bio, '测试')
  assert.equal((await fetch(new URL(user.avatar_url, base))).headers.get('content-type'), 'image/jpeg')
  assert.equal((await profile(b, a)).user.following, false)
  await Promise.all([follow(a, b), follow(b, a), follow(a, b)])
  const mutual = await profile(b, a)
  assert.ok(mutual.user.following && mutual.user.followed_by)
  assert.equal(mutual.stats.follower_count, 1)
  await follow(a, c)
  const list = a.path + '/following?limit=1'
  const first = await call(list)
  assert.equal(first.items[0].id, c.id)
  const second = await call(list + '&cursor=' + first.next_cursor)
  assert.equal(second.items[0].id, b.id)
  assert.equal(second.has_more, false)
  assert.equal((await call(c.path + '/followers')).items[0].id, a.id)
  const batch = await call('/relationships?ids=' + [b.id, c.id].join(','), a)
  assert.ok(batch.items.length === 2 && batch.items.every((u) => u.following))
  await remove(a, b)
  await remove(a, b)
  assert.equal((await profile(b, a)).user.following, false)
  await follow(a, b)
  assert.equal((await call(list)).items[0].id, b.id)
  assert.equal((await profile(a)).stats.following_count, 2)
  console.log('PASS: profile avatar, concurrent follow, mutual, public pagination, removal and refollow')
} finally {
  await Promise.all([a, b, c].map((u) => call('/auth/logout', u, 'POST')))
}
