import { renderHook, act } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { useForegroundInterval } from './useForegroundInterval'

describe('useForegroundInterval', () => {
  const setHidden = (hidden: boolean) => {
    Object.defineProperty(document, 'hidden', { configurable: true, value: hidden })
  }

  beforeEach(() => {
    vi.useFakeTimers()
    setHidden(false)
  })

  afterEach(() => {
    vi.useRealTimers()
    setHidden(false)
  })

  it('polls while visible and skips ticks while hidden', () => {
    const cb = vi.fn()
    renderHook(() => useForegroundInterval(cb, 5000))

    act(() => { vi.advanceTimersByTime(5000) })
    expect(cb).toHaveBeenCalledTimes(1)

    setHidden(true)
    act(() => { vi.advanceTimersByTime(15000) })
    expect(cb).toHaveBeenCalledTimes(1)
  })

  it('refreshes immediately when returning to foreground or coming online', () => {
    const cb = vi.fn()
    renderHook(() => useForegroundInterval(cb, 30000))

    setHidden(true)
    act(() => { document.dispatchEvent(new Event('visibilitychange')) })
    expect(cb).toHaveBeenCalledTimes(0)

    setHidden(false)
    act(() => { document.dispatchEvent(new Event('visibilitychange')) })
    expect(cb).toHaveBeenCalledTimes(1)

    act(() => { window.dispatchEvent(new Event('online')) })
    expect(cb).toHaveBeenCalledTimes(2)
  })
})
