import { useEffect, useState } from 'react'
import { request } from './api'

const defaults = { max_mb: 500, cover_mb: 5, min_seconds: 1, max_seconds: 300, drafts: 20, active: 5 }
export function useLimits() {
  const [limits, setLimits] = useState(defaults)
  useEffect(() => {
    const controller = new AbortController()
    request<typeof defaults>('/media/limits', 'GET', undefined, undefined, controller.signal)
      .then(setLimits)
      .catch(() => {
        /* The backend enforces limits even if the hints are unavailable. */
      })
    return () => controller.abort()
  }, [])
  return limits
}
