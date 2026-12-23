// Run only against a development environment. Creates three test accounts and deletes both test videos.
import { strict as assert } from 'node:assert'
import { randomUUID } from 'node:crypto'
import { readFile } from 'node:fs/promises'

const base = (process.env.BASE_URL ?? 'http://127.0.0.1:8080') + '/api/v1'
const file = await readFile(process.argv[2])
const request = async (path, token, status = 200, method = 'GET', data, key) => {
  const res = await fetch(base + path, {
    method,
    headers: {
      'Content-Type': 'application/json',
      ...(key && { 'Idempotency-Key': key }),
      ...(token && { Authorization: 'Bearer ' + token }),
    },
    body: data && JSON.stringify(data),
    signal: AbortSignal.timeout(8000),
  })
  const body = await res.json()
  assert.equal(res.status, status, path + ' returned ' + res.status + ' code ' + body.code)
  assert.equal(body.code === 0, res.ok)
  return body.data
}
async function signup() {
  const credentials = { username: 'media_' + randomUUID().slice(0, 8), password: randomUUID() }
  await request('/auth/register', null, 201, 'POST', credentials)
  return (await request('/auth/login', null, 200, 'POST', credentials)).token
}
const owner = await signup(),
  other = await signup(),
  spare = await signup()
const following = (suffix = '') => request('/feed/following?limit=1' + suffix, other)
async function transfer(bytes) {
  const input = { request_id: randomUUID(), size: bytes.length }
  const apply = () => request('/media/uploads', owner, 200, 'POST', input)
  const [grant, retry] = await Promise.all([apply(), apply()])
  const id = grant.asset.id
  assert.equal(id, retry.asset.id)
  assert.equal(typeof id, 'string')
  const path = '/media/' + id
  await request(path + '/confirm', owner, 409, 'POST')
  const put = (body) => fetch(grant.upload_url, { method: 'PUT', headers: grant.headers, body })
  assert.equal((await put(bytes.subarray(1))).status, 403, 'unsigned size change')
  const first = await put(bytes)
  assert.equal(first.status, 200, 'PUT failed: ' + first.status)
  assert.equal((await put(Buffer.alloc(bytes.length))).status, 412)
  for (const suffix of ['', '/preview', '/events']) await request(path + suffix, other, 404)
  await request(path + '/confirm', other, 404, 'POST')
  await request(path, other, 404, 'DELETE')
  await request(path + '/confirm', owner, 202, 'POST')
  const signal = AbortSignal.timeout(50000)
  while (!signal.aborted) {
    const stream = await fetch(base + path + '/events', {
      headers: { Authorization: 'Bearer ' + owner, Accept: 'text/event-stream' },
      signal,
    })
    assert.match(stream.headers.get('content-type'), /^text\/event-stream/)
    for (const frame of (await stream.text()).split(/\r?\n\r?\n/)) {
      const line = frame.split(/\r?\n/).find((line) => line.startsWith('data:'))
      if (!line) continue
      const state = JSON.parse(line.slice(5))
      console.log('SSE', state.id, state.state, state.failure || '')
      if (state.state !== 'verifying') return state
    }
  }
  throw new Error('verification timeout')
}
try {
  await request('/media/uploads', null, 401)
  await request('/media/uploads', owner, 400, 'POST', { request_id: randomUUID(), size: 500000001 })
  const ready = await transfer(file)
  assert.equal(ready.state, 'ready')
  assert.ok(ready.duration_ms > 0 && ready.width > 0 && ready.height > 0)
  assert.equal(typeof ready.video_id, 'string')
  const path = '/media/' + ready.id
  assert.equal((await request(path + '/confirm', owner, 200, 'POST')).video_id, ready.video_id)
  const link = (await request(path + '/preview', owner)).url
  const read = await fetch(link, { headers: { Range: 'bytes=0-63' } })
  assert.equal(read.status, 206)
  assert.ok(ready.bitrate_bps > 0)
  const optimized = Buffer.from(await read.arrayBuffer())
  assert.equal(optimized.toString('ascii', 4, 8), 'ftyp')
  if (file.indexOf('moov') < file.indexOf('mdat')) assert.deepEqual(optimized, file.subarray(0, 64))
  else assert.ok(optimized.includes('moov'), 'optimized moov missing')
  await request(path, owner, 409, 'DELETE')
  const bad = await transfer(Buffer.from('not an mp4'))
  assert.equal(bad.failure, 'invalid_media')
  await request('/media/' + bad.id + '/preview', owner, 409)
  const cancelled = await request('/media/uploads', owner, 200, 'POST', {
    request_id: randomUUID(),
    size: 25,
  })
  await request('/media/' + cancelled.asset.id, owner, 200, 'DELETE')
  const items = (await request('/media/uploads', owner)).items
  assert.equal(items.filter((a) => a.state === 'ready').length, 1)
  assert.ok(!items.some((a) => a.id === cancelled.asset.id))
  assert.equal((await request('/media/uploads', other)).items.length, 0)
  const video = '/videos/' + ready.video_id
  const get = () => request(video, owner)
  const edit = (version, title) =>
    request(video, owner, 200, 'PATCH', { version, title, description: 'demo' })
  await request(video, other, 404)
  await request(video + '/playback', null, 404, 'POST')
  let draft = await get()
  for (let attempt = 0; !draft.cover_url && attempt < 35; attempt++) {
    await new Promise((resolve) => setTimeout(resolve, 1000))
    draft = await get()
  }
  assert.ok(draft.generated_cover && draft.cover_url, 'worker did not generate a cover')
  const img = await fetch(draft.cover_url)
  assert.equal(img.status, 200)
  const bytes = Buffer.from(await img.arrayBuffer())
  assert.equal(bytes.readUInt16BE(), 0xffd8)
  const change = (token, body) =>
    fetch(base + video + '/cover?version=' + draft.version, {
      method: 'PUT',
      headers: { Authorization: 'Bearer ' + token, 'Content-Type': 'image/jpeg' },
      body,
    })
  assert.equal((await change(other, bytes)).status, 404)
  assert.equal((await change(owner, Buffer.from('bad'))).status, 400)
  assert.equal((await change(owner, bytes)).status, 200)
  draft = await get()
  assert.ok(draft.custom_cover)
  await request(video + '/cover', owner, 200, 'DELETE', { version: draft.version })
  draft = await get()
  assert.equal(draft.custom_cover, false)
  await edit(draft.version, 'draft')
  await request(video, owner, 409, 'PATCH', { version: draft.version, title: 'stale', description: '' })
  const publication = {
    version: (await get()).version,
    visibility: 'private',
    title: 'Published',
    description: 'demo',
  }
  await request(video + '/publish', owner, 400, 'POST', { ...publication, title: '  ' })
  await request(video + '/publish', owner, 200, 'POST', publication)
  await request(video + '/publish', owner, 409, 'POST', publication)
  await request(video, other, 404)
  const mine = await request('/me/videos', owner)
  assert.equal(mine.items.length, 1)
  assert.ok(!mine.items[0].first_public_at)
  const visibility = async (scope) =>
    request(video + '/visibility', owner, 200, 'PATCH', {
      version: (await get()).version,
      visibility: scope,
    })
  await request('/feed/following', null, 401)
  await request('/feed/following?cursor=bad', other, 400)
  assert.equal((await following()).items.length, 0)
  const ownerID = (await request('/users/me', owner)).user.id
  const spareID = (await request('/users/me', spare)).user.id
  const follow = '/users/' + ownerID + '/follow'
  await request('/users/' + spareID + '/follow', other, 200, 'PUT')
  await request(follow, other, 200, 'PUT')
  assert.equal((await following()).items.length, 0)
  await visibility('public')
  const published = await request(video, null)
  assert.equal((await following()).items[0].id, ready.video_id)
  assert.equal((await request('/feed/following', owner)).items.length, 0)
  const batch = async (token) => (await request('/interactions?ids=' + ready.video_id, token)).items[0]
  const comments = video + '/comments'
  await request(comments, null, 401, 'POST', { body: 'guest' }, randomUUID())
  await request(comments, other, 400, 'POST', { body: '  ' }, randomUUID())
  const commentKey = randomUUID()
  const post = (token, body, parent_id, key = randomUUID()) =>
    request(comments, token, 200, 'POST', { body, parent_id }, key)
  const [root, duplicate] = await Promise.all([
    post(other, '原评论', undefined, commentKey),
    post(other, '原评论', undefined, commentKey),
  ])
  assert.equal(root.id, duplicate.id)
  await request(comments, other, 409, 'POST', { body: '不同正文' }, commentKey)
  const thread = comments + '/' + root.id
  const reply = await post(owner, '创作者回复', root.id)
  await post(spare, '继续回复', reply.id)
  const secondRoot = await post(owner, '第二条')
  const page = await request(comments + '?limit=1', null)
  assert.equal(page.items[0].id, secondRoot.id)
  assert.equal(page.total, 4)
  assert.equal((await get()).comment_count, 4)
  assert.equal(
    (await request(comments + '?limit=1&cursor=' + page.next_cursor, null)).items[0].id,
    root.id,
  )
  await request(comments + '?sort=hot&cursor=' + page.next_cursor, null, 400)
  const op = randomUUID()
  const react = (method, key) => request(thread + '/like', spare, 200, method, undefined, key)
  await request(thread + '/like', spare, 400, 'PUT')
  assert.deepEqual(await react('PUT', op), { liked: true, changed: true })
  assert.equal((await react('PUT', op)).changed, false)
  const rootState = async () => (await request(comments + '?sort=hot', spare)).items.find(c => c.id === root.id)
  const projected = async n => {
    for (let i = 0; i < 80; i++) {
      if ((await rootState()).like_count === n) return
      await new Promise(resolve => setTimeout(resolve, 100))
    }
    assert.fail('comment count did not converge')
  }
  assert.ok((await rootState()).liked)
  await projected(1)
  assert.equal((await request(comments + '?sort=hot', spare)).items[0].id, root.id)
  assert.equal((await request(comments + '?sort=hot', null)).items[0].liked, false)
  assert.equal((await react('DELETE', randomUUID())).liked, false)
  assert.equal((await react('PUT', op)).liked, false)
  assert.equal((await rootState()).liked, false)
  await projected(0)
  await react('PUT', randomUUID())
  await projected(1)
  const replies = (await request(thread + '/replies', null)).items
  assert.ok(replies[0].is_creator)
  assert.equal(replies[1].parent_id, reply.id)
  await request(thread, spare, 404, 'DELETE')
  await request(thread, owner, 200, 'DELETE')
  await request(thread, owner, 200, 'DELETE')
  const deleted = (await request(comments, null)).items.find((c) => c.id === root.id)
  assert.ok(deleted.deleted && !deleted.body && !deleted.author && deleted.reply_count === 2)
  assert.equal((await get()).comment_count, 3)
  console.log('PASS: comments, replies, idempotency, hot, deletion and privacy')
  const now = Date.now()
  const event = {
    session_id: randomUUID(),
    video_id: ready.video_id,
    source: 'latest',
    started_ms: now - 9600,
    observed_ms: now - 4900,
    seq: 2,
    position_ms: 700,
    watched_ms: 2400,
    first_frame_ms: 100,
    completions: 0,
    replays: 0,
    finished: false,
  }
  const send = (samples, token = other, status = 202) =>
    request('/playback/events', token, status, 'POST', { samples })
  const history = () => request('/me/history', other)
  const analytics = () => request(video + '/analytics', owner)
  await request('/me/history', null, 401)
  await request(video + '/analytics', other, 404)
  await send([{ ...event, watched_ms: 99999 }], other, 400)
  await send([], other, 400)
  assert.equal((await get()).view_count, 0)
  assert.equal((await send([event, event])).accepted, 2)
  const final = {
    ...event,
    seq: 3,
    observed_ms: now,
    position_ms: 300,
    watched_ms: 5200,
    completions: 1,
    replays: 1,
    finished: true,
  }
  await send([final, event])
  const guest = { ...event, session_id: randomUUID(), finished: true }
  await send([guest, { ...guest, session_id: randomUUID(), watched_ms: 200 }], null)
  for (let tries = 0; tries < 80; tries++) {
    const a = await analytics()
    if (a.items.reduce((n, x) => n + x.impressions, 0) === 3 && a.items.some((x) => x.replays === 1))
      break
    await new Promise((resolve) => setTimeout(resolve, 100))
  }
  assert.equal((await get()).view_count, 2)
  assert.equal((await history()).items[0].position_ms, 300)
  assert.equal((await request('/me/history', owner)).items.length, 0)
  const window = (await analytics()).items
  assert.equal(
    window.reduce((n, x) => n + x.skips, 0),
    1,
  )
  assert.equal(
    window.reduce((n, x) => n + x.watched_ms, 0),
    7800,
  )
  console.log('PASS: watch retries, guest views, skip, history, creator metrics')
  const grants = (ids, token, status = 200) =>
    request('/playback/grants', token, status, 'POST', { video_ids: ids })
  await grants([], owner, 400)
  await grants(Array(6).fill(ready.video_id), owner, 400)
  assert.equal((await grants([ready.video_id, ready.video_id, '1'], null)).items.length, 1)
  const like = (on, key = randomUUID(), status = 200) =>
    request(video + '/like', other, status, on ? 'PUT' : 'DELETE', undefined, key)
  const authorLikes = async () =>
    (await request('/users/' + published.author.id + '/profile', null)).stats.received_like_count
  async function waitCount(count) {
    for (let attempt = 0; attempt < 60; attempt++) {
      if ((await batch(null)).like_count === count && (await authorLikes()) === count) return
      await new Promise((resolve) => setTimeout(resolve, 150))
    }
    assert.fail('like projection did not converge')
  }
  await request('/me/likes', null, 401)
  await request('/me/favorites', null, 401)
  await request(video + '/like', other, 400, 'PUT')
  const key = randomUUID()
  const duplicates = await Promise.all(Array.from({ length: 8 }, () => like(true, key)))
  assert.equal(duplicates.filter((x) => x.changed).length, 1)
  assert.equal((await batch(other)).liked, true)
  assert.equal((await request('/me/likes', other)).items[0].id, ready.video_id)
  await waitCount(1)
  await like(false)
  assert.equal((await like(true, key)).liked, false)
  await waitCount(0)
  await like(true)
  await waitCount(1)
  const folder = async (name) => (await request('/me/folders', other, 200, 'POST', { name })).id
  const folders = [await folder('Go'), await folder('Redis')]
  const save = async (ids, who = other, status = 200) =>
    request(video + '/favorite', who, status, 'PUT', { folder_ids: ids })
  await save(folders, owner, 400)
  await save(folders)
  await save(folders)
  assert.equal((await batch(null)).favorite_count, 1)
  assert.equal((await batch(other)).folder_ids.length, 2)
  assert.equal((await request('/me/favorites?folder=' + folders[1], other)).items.length, 1)
  await request('/me/folders/' + folders[0], owner, 404, 'DELETE')
  await request('/me/folders/' + folders[0], other, 200, 'DELETE')
  await save([])
  assert.equal((await request('/me/favorites?folder=none', other)).items.length, 1)
  assert.equal((await request('/me/favorites', owner)).items.length, 0)
  assert.equal((await batch(null)).favorite_count, 1)
  assert.ok(published.first_public_at)
  const list = () => request('/users/' + published.author.id + '/videos', null)
  assert.equal((await list()).items[0].id, ready.video_id)
  assert.equal((await request('/videos?limit=1', null)).items[0].id, ready.video_id)
  await request('/videos?cursor=bad', null, 400)
  const play = await request(video + '/playback', null, 200, 'POST')
  assert.equal((await fetch(play.url, { headers: { Range: 'bytes=0-21' } })).status, 206)
  await visibility('private')
  await request(comments, null, 404)
  await request(thread + '/replies', owner, 404)
  await request(comments, other, 404, 'POST', { body: 'hidden' }, randomUUID())
  assert.equal((await history()).items.length, 0)
  assert.equal((await send([event])).accepted, 0)
  assert.equal((await grants([ready.video_id], other)).items.length, 0)
  assert.equal((await grants([ready.video_id], owner)).items.length, 1)
  assert.equal((await following()).items.length, 0)
  await request(video + '/playback', other, 404, 'POST')
  await like(true, randomUUID(), 404)
  await save([], other, 404)
  assert.equal(await authorLikes(), 1)
  for (const path of ['/me/favorites', '/me/likes']) {
    const hidden = (await request(path, other)).items[0]
    assert.ok(hidden.unavailable && !hidden.title && !hidden.cover_url)
  }
  await request(video + '/favorite', other, 200, 'DELETE')
  assert.equal((await list()).items.length, 0)
  await visibility('public')
  assert.equal((await get()).first_public_at, published.first_public_at)
  const second = await transfer(file)
  const secondPath = '/videos/' + second.video_id
  let nextDraft = await request(secondPath, owner)
  for (let attempt = 0; !nextDraft.generated_cover && attempt < 35; attempt++) {
    await new Promise((resolve) => setTimeout(resolve, 1000))
    nextDraft = await request(secondPath, owner)
  }
  await request(secondPath + '/publish', owner, 200, 'POST', {
    ...publication,
    version: nextDraft.version,
    visibility: 'public',
  })
  // In a fresh test stack set SMALL=1, WINDOW=2 and supply the diagnostics URL.
  // A correct fallback alone must not hide a broken Kafka -> inbox path.
  if (process.env.FT_TEST_METRICS_URL) {
    let hybrid = false
    for (let attempt = 0; attempt < 60; attempt++) {
      await following()
      const stats = await (await fetch(process.env.FT_TEST_METRICS_URL)).text()
      assert.ok(stats.includes("frametide_comment_like_mutations_total{"))
      assert.ok(stats.includes("frametide_like_mutations_total{"))
      if (/frametide_following_reads_total\{path="hybrid"\} [1-9]/.test(stats)) {
        hybrid = true
        break
      }
      await new Promise((resolve) => setTimeout(resolve, 200))
    }
    assert.ok(hybrid, 'hybrid path never served the new publication')
    console.log('PASS Kafka delivery + hybrid path')
  }
  const pair = await grants([ready.video_id, second.video_id], null)
  assert.deepEqual(
    pair.items.map((v) => v.video_id),
    [ready.video_id, second.video_id],
  )
  assert.equal((await fetch(pair.items[1].url, { headers: { Range: 'bytes=0-31' } })).status, 206)
  const page1 = await following()
  assert.equal(page1.items[0].id, second.video_id)
  assert.ok(page1.items[0].relationship.following)
  assert.ok(page1.items[0].playback.url)
  const latest = await request('/feed/latest?limit=3', null)
  assert.equal(latest.items.filter((x) => x.playback).length, 2)
  assert.equal(latest.items[0].playback.video_id, second.video_id)
  assert.equal(
    (await fetch(latest.items[0].playback.url, { headers: { Range: 'bytes=0-63' } })).status,
    206,
  )
  assert.ok(page1.next_cursor)
  const page2 = await following('&cursor=' + page1.next_cursor)
  assert.equal(page2.items[0].id, ready.video_id)
  assert.equal(page2.has_more, false)
  assert.ok(!page2.items[0].playback)
  assert.ok(page2.items[0].interaction.liked)
  await request(follow, other, 200, 'DELETE')
  assert.equal((await following()).items.length, 0)
  await request(follow, other, 200, 'PUT')
  assert.equal((await following()).items[0].id, second.video_id)
  const byAuthor = '/users/' + published.author.id + '/videos?limit=1'
  const first = await request(byAuthor, null)
  assert.ok(first.has_more && first.next_cursor)
  assert.equal(first.items[0].id, second.video_id)
  const last = await request(byAuthor + '&cursor=' + first.next_cursor, null)
  assert.equal(last.has_more, false)
  assert.equal(last.items[0].id, ready.video_id)
  await request(secondPath, owner, 200, 'DELETE', {
    version: (await request(secondPath, owner)).version,
  })
  const deletion = { version: (await get()).version }
  await request(video, other, 404, 'DELETE', deletion)
  await request(video, owner, 200, 'DELETE', deletion)
  await request(video, owner, 200, 'DELETE', deletion)
  await request(video + '/playback', owner, 404, 'POST')
  await request(comments, owner, 404)
  assert.equal((await grants([ready.video_id], owner)).items.length, 0)
  assert.equal(await authorLikes(), 0)
  assert.equal((await following()).items.length, 0)
  await like(false)
  assert.equal((await request('/me/likes', other)).items.length, 0)
  console.log('PASS: likes, replay, counters, folders, removal and privacy')
  assert.equal((await list()).items.length, 0)
  console.log(
    'PASS: publication, covers, access, playback, deletion, conditional write, access control, async draft, range, invalid input and cancellation',
  )
} finally {
  await Promise.all([owner, other, spare].map((token) => request('/auth/logout', token, 200, 'POST')))
}
