// Run only against a development environment. Creates two test accounts and deletes both test videos.
import { strict as assert } from 'node:assert'
import { randomUUID } from 'node:crypto'
import { readFile } from 'node:fs/promises'

const base = (process.env.BASE_URL ?? 'http://127.0.0.1:8080') + '/api/v1'
const file = await readFile(process.argv[2])
const request = async (path, token, status = 200, method = 'GET', data) => {
  const res = await fetch(base + path, {
    method,
    headers: { 'Content-Type': 'application/json', ...(token && { Authorization: 'Bearer ' + token }) },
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
  other = await signup()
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
  assert.deepEqual(Buffer.from(await read.arrayBuffer()), file.subarray(0, 64))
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
  await visibility('public')
  const published = await request(video, null)
  assert.ok(published.first_public_at)
  const list = () => request('/users/' + published.author.id + '/videos', null)
  assert.equal((await list()).items[0].id, ready.video_id)
  assert.equal((await request('/videos?limit=1', null)).items[0].id, ready.video_id)
  await request('/videos?cursor=bad', null, 400)
  const play = await request(video + '/playback', null, 200, 'POST')
  assert.equal((await fetch(play.url, { headers: { Range: 'bytes=0-21' } })).status, 206)
  await visibility('private')
  await request(video + '/playback', other, 404, 'POST')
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
  assert.equal((await list()).items.length, 0)
  console.log(
    'PASS: publication, covers, access, playback, deletion, conditional write, access control, async draft, range, invalid input and cancellation',
  )
} finally {
  await Promise.all([owner, other].map((token) => request('/auth/logout', token, 200, 'POST')))
}
