import { useEffect, useState } from 'react'
import { getMonitorSettings, isCanceledRequest } from './api'

let cachedHostMonitorEnabled: boolean | null = null
const listeners = new Set<(enabled: boolean) => void>()

export function setCachedHostMonitorEnabled(enabled: boolean) {
  cachedHostMonitorEnabled = enabled
  listeners.forEach((fn) => fn(enabled))
}

export function useHostMonitorEnabled(): boolean {
  const [enabled, setEnabled] = useState<boolean>(cachedHostMonitorEnabled ?? true)

  useEffect(() => {
    const onUpdate = (next: boolean) => setEnabled(next)
    listeners.add(onUpdate)
    const controller = new AbortController()
    getMonitorSettings(controller.signal)
      .then((res) => {
        if (controller.signal.aborted) return
        const next = res?.host_monitor_enabled !== false
        setCachedHostMonitorEnabled(next)
      })
      .catch((err) => {
        if (isCanceledRequest(err)) return
      })
    return () => {
      controller.abort()
      listeners.delete(onUpdate)
    }
  }, [])

  return enabled
}
