import { useEffect, useRef } from 'react'

/**
 * Runs a polling callback on a fixed interval while the page is visible,
 * and triggers an immediate refresh when returning to the foreground or
 * regaining network connectivity (critical on mobile browsers that suspend
 * background sockets).
 */
export function useForegroundInterval(
  callback: () => void,
  intervalMs: number,
  enabled = true,
) {
  const cbRef = useRef(callback)
  cbRef.current = callback

  useEffect(() => {
    if (!enabled || intervalMs <= 0) return
    const runIfVisible = () => {
      if (typeof document !== 'undefined' && document.hidden) return
      cbRef.current()
    }
    const timer = window.setInterval(runIfVisible, intervalMs)
    document.addEventListener('visibilitychange', runIfVisible)
    window.addEventListener('online', runIfVisible)
    return () => {
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', runIfVisible)
      window.removeEventListener('online', runIfVisible)
    }
  }, [intervalMs, enabled])
}
