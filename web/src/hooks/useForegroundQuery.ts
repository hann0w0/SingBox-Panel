import { useCallback, useEffect, useRef, useState } from 'react'
import { errMsg, isCanceledRequest } from '../lib/api'
import { useForegroundInterval } from './useForegroundInterval'

export function useForegroundQuery<T>(
  query: (signal: AbortSignal) => Promise<T>,
  interval: number,
  enabled = true,
) {
  const request = useRef<AbortController | null>(null)
  const [data, setData] = useState<T | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [loading, setLoading] = useState(enabled)

  const refresh = useCallback(async () => {
    if (!enabled) return
    request.current?.abort()
    const controller = new AbortController()
    request.current = controller
    try {
      const next = await query(controller.signal)
      if (controller.signal.aborted) return
      setData(next)
      setError(null)
    } catch (cause) {
      if (!controller.signal.aborted && !isCanceledRequest(cause)) setError(errMsg(cause))
    } finally {
      if (!controller.signal.aborted) setLoading(false)
    }
  }, [query, enabled])

  useEffect(() => {
    if (!enabled) {
      request.current?.abort()
      setLoading(false)
      return
    }
    setData(null)
    setLoading(true)
    setError(null)
    void refresh()
    return () => request.current?.abort()
  }, [refresh, enabled])
  useForegroundInterval(refresh, interval, enabled)

  const replace = (value: T) => {
    request.current?.abort()
    setLoading(false)
    setError(null)
    setData(value)
  }
  return { data, error, loading, refresh, replace }
}
