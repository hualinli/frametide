import { useEffect, useState } from 'react'
import { RefreshCw } from 'lucide-react'
import { describe, request } from './api'
import './watch.css'

type Minute = {
  minute: string
  source: 'latest' | 'following' | 'detail'
  impressions: number
  starts: number
  views: number
  completed: number
  skips: number
  replays: number
  watched_ms: number
}
type Stats = { since: string; items: Minute[] }
export function WatchStats({ id, token }: { id: string; token: string }) {
  const [report, setReport] = useState<Stats>()
  const [error, setError] = useState('')
  const [refresh, setRefresh] = useState(0)
  useEffect(() => {
    const abort = new AbortController()
    async function load() {
      try {
        const data = await request<Stats>(
          '/videos/' + id + '/analytics',
          'GET',
          undefined,
          token,
          abort.signal,
        )
        if (!abort.signal.aborted) {
          setReport(data)
          setError('')
        }
      } catch (e) {
        if (!abort.signal.aborted) setError(describe(e))
      }
    }
    void load()
    const timer = setInterval(() => {
      if (!document.hidden) void load()
    }, 15000)
    return () => {
      abort.abort()
      clearInterval(timer)
    }
  }, [id, token, refresh])
  const data = report?.items || []
  const total = (key: Exclude<keyof Minute, 'minute' | 'source'>) =>
    data.reduce((sum, r) => sum + r[key], 0)
  const starts = total('starts')
  const series = Array<number>(60).fill(0)
  if (report)
    for (const r of data) {
      const i = Math.round((Date.parse(r.minute) - Date.parse(report.since)) / 60000)
      if (i >= 0 && i < 60) series[i] += r.views
    }
  const peak = Math.max(1, ...series)
  return (
    <section className="watch-stats" aria-label="播放分析">
      <div>
        <strong>播放分析</strong>
        <span>近 60 分钟</span>
        <button onClick={() => setRefresh(refresh + 1)} aria-label="刷新播放分析">
          <RefreshCw size={15} />
        </button>
      </div>
      {error && (
        <p className="error" role="alert">
          {error}
        </p>
      )}
      {report ? (
        <>
          <dl>
            <div>
              <dt>曝光</dt>
              <dd>{total('impressions')}</dd>
            </div>
            <div>
              <dt>有效播放</dt>
              <dd>{total('views')}</dd>
            </div>
            <div>
              <dt>完播率</dt>
              <dd>{starts ? Math.round((total('completed') / starts) * 100) + '%' : '—'}</dd>
            </div>
            <div>
              <dt>平均观看</dt>
              <dd>{starts ? (total('watched_ms') / starts / 1000).toFixed(1) + 's' : '—'}</dd>
            </div>
          </dl>
          <div className="view-trend" aria-label="每分钟有效播放">
            {series.map((v, i) => (
              <i
                key={i}
                style={{ height: Math.max(5, (v / peak) * 100) + '%', opacity: v ? 1 : 0.17 }}
                title={
                  new Date(Date.parse(report.since) + i * 60000).toLocaleTimeString('zh-CN') +
                  ' · ' +
                  v +
                  ' 次播放'
                }
              />
            ))}
          </div>
          <p>
            起播 {starts} · 完播 {total('completed')} · 重播 {total('replays')} · 快速划走{' '}
            {total('skips')}
          </p>
          <p>按观看开始时间归集，每 15 秒更新</p>
        </>
      ) : (
        !error && <p>正在加载…</p>
      )}
    </section>
  )
}
