import { useCallback, useEffect, useRef, useState } from 'react'
import { errMsg, isCanceledRequest } from '../lib/api'
import { useForegroundInterval } from './useForegroundInterval'

export function useForegroundQuery<T>(query: (signal: AbortSignal) => Promise<T>, interval: number) {
  const request = useRef<AbortController | null>(null)
  const [data, setData] = useState<T | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [loading, setLoading] = useState(true)

  const refresh = useCallback(async () => {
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
  }, [query])

  useEffect(() => {
    setData(null)
    setLoading(true)
    setError(null)
    void refresh()
    return () => request.current?.abort()
  }, [refresh])
  useForegroundInterval(refresh, interval)

  const replace = (value: T) => {
    request.current?.abort()
    setLoading(false)
    setError(null)
    setData(value)
  }
  return { data, error, loading, refresh, replace }
}
