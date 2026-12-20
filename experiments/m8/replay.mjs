// Writes synthetic guest views. Only run on a quiet, disposable local fixture.
import { randomUUID } from 'node:crypto'
import assert from 'node:assert/strict'
const base = new URL(process.env.BASE_URL)
assert.equal(base.hostname, '127.0.0.1')
const id = process.argv[2]
assert.match(id, /^[1-9]\d*$/)
const url = base.origin + '/api/v1'
async function count() {
  const r = await fetch(url + '/videos/' + id)
  assert.equal(r.status, 200)
  const data = (await r.json()).data
  assert.ok(data.duration_ms >= 3000)
  return data.view_count
}
const sleep = (n) => new Promise((r) => setTimeout(r, n))
async function trial(width, n) {
  const initial = await count()
  const now = Date.now()
  const input = []
  for (let i = 0; i < n; i++) {
    const view = {
      session_id: randomUUID(),
      video_id: id,
      source: 'latest',
      started_ms: now - 5000,
      observed_ms: now,
      seq: 2,
      first_frame_ms: 50,
      watched_ms: 2250,
      position_ms: 2250,
      completions: 0,
      replays: 0,
      finished: true,
    }
    input.push(view, view, {
      ...view,
      seq: 1,
      observed_ms: now - 4900,
      watched_ms: 25,
      position_ms: 25,
      finished: false,
    })
  }
  const elapsed = []
  let index = 0
  const start = performance.now()
  await Promise.all(
    Array.from({ length: 8 }, async () => {
      while (index < input.length) {
        const samples = input.slice(index, index + width)
        index += width
        const t = performance.now()
        const r = await fetch(url + '/playback/events', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ samples }),
          signal: AbortSignal.timeout(10000),
        })
        assert.equal(r.status, 202)
        assert.equal((await r.json()).data.accepted, samples.length)
        elapsed.push(performance.now() - t)
      }
    }),
  )
  const ack = performance.now()
  while ((await count()) < initial + n) {
    assert.ok(performance.now() - start < 60000, 'projection timeout')
    await sleep(25)
  }
  const catchup = performance.now()
  await sleep(400)
  const delta = (await count()) - initial
  assert.equal(delta, n)
  elapsed.sort((a, b) => a - b)
  return [
    width,
    n,
    input.length,
    elapsed.length,
    Math.round((1000 * input.length) / (ack - start)),
    elapsed[Math.ceil(0.95 * elapsed.length) - 1].toFixed(2),
    Math.round(ack - start),
    Math.round(catchup - ack),
    delta,
  ].join(',')
}
await trial(16, 64)
console.log(
  'width,sessions,samples,http_requests,ack_samples_per_sec,p95_request_ms,ack_ms,tail_ms,view_delta',
)
for (let round = 0; round < 3; round++) {
  for (const width of round === 1 ? [16, 1] : [1, 16]) console.log(await trial(width, 1024))
}
