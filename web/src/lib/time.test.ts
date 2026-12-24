import { describe, expect, it } from 'vitest'
import {
  formatDateTime,
  formatMonthDay,
  formatMonthDayHM,
  formatMonthDayHMS,
  formatTimeHM,
  formatTimeHMS,
} from './time'

describe('Asia/Shanghai time formatting', () => {
  it('formats UTC instants consistently in Asia/Shanghai regardless of host timezone', () => {
    // 2026-12-23T16:05:09Z is 2026-12-24 00:05:09 in Asia/Shanghai (UTC+8).
    const iso = '2026-12-23T16:05:09Z'
    expect(formatMonthDay(iso)).toBe('12/24')
    expect(formatTimeHM(iso)).toBe('00:05')
    expect(formatTimeHMS(iso)).toBe('00:05:09')
    expect(formatMonthDayHM(iso)).toBe('12-24 00:05')
    expect(formatMonthDayHMS(iso)).toBe('12-24 00:05:09')
    expect(formatDateTime(iso)).toBe('2026-12-24 00:05:09')
  })

  it('respects an explicit timezone override when provided', () => {
    expect(formatMonthDay('2026-12-23T16:05:09Z', 'UTC')).toBe('12/23')
  })
})
