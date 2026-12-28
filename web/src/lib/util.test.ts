import { describe, expect, it } from 'vitest'

import {
  SHADOWSOCKS_METHODS,
  daysUntil,
  formatBytes,
  formatTrafficLimitInput,
  parseTrafficLimitInput,
  relativeTime,
  toCSV,
  validateGoDuration,
} from './util'

describe('Shadowsocks methods', () => {
  it('offers aes-128-gcm in every form through the shared method list', () => {
    expect(SHADOWSOCKS_METHODS).toContain('aes-128-gcm')
    expect(new Set(SHADOWSOCKS_METHODS).size).toBe(SHADOWSOCKS_METHODS.length)
  })
})

describe('usage helpers', () => {
  const now = Date.parse('2026-10-03T12:00:00Z')
  it('renders relative times', () => {
    expect(relativeTime(null, now)).toBe('—')
    expect(relativeTime('2026-10-03T11:59:30Z', now)).toBe('刚刚')
    expect(relativeTime('2026-10-03T11:15:00Z', now)).toBe('45 分钟前')
    expect(relativeTime('2026-10-03T07:00:00Z', now)).toBe('5 小时前')
    expect(relativeTime('2026-09-30T12:00:00Z', now)).toBe('3 天前')
  })
  it('counts days until expiry', () => {
    expect(daysUntil('2026-10-10T12:00:00Z', now)).toBe(7)
    expect(daysUntil('2026-10-02T12:00:00Z', now)).toBe(-1)
    expect(daysUntil(null, now)).toBeNull()
  })
  it('quotes CSV cells', () => {
    expect(toCSV([['a', 'b,c'], ['say "hi"', 1]])).toBe('\uFEFFa,"b,c"\r\n"say ""hi""",1')
  })
})

describe('Go duration validation', () => {
  it('accepts sing-box duration strings and rejects invalid values', () => {
    for (const value of ['300ms', '2m30s', '1.5s', '.5s', '+300ms', '1μs', '']) {
      expect(validateGoDuration(value)).toBeUndefined()
    }
    expect(validateGoDuration('0ms')).toContain('大于 0')
    expect(validateGoDuration('5')).toContain('请输入时长')
    expect(validateGoDuration('-1s')).toContain('请输入时长')
  })
})

describe('traffic limit auto-unit parsing and formatting', () => {
  const GIB = 1024 ** 3
  const TIB = 1024 ** 4

  it('parses unit suffixes case-insensitively using binary (1024) units', () => {
    expect(parseTrafficLimitInput('')).toBe(0)
    expect(parseTrafficLimitInput('0')).toBe(0)
    expect(parseTrafficLimitInput('1000g')).toBe(1000 * GIB)
    expect(parseTrafficLimitInput('1000 GB')).toBe(1000 * GIB)
    expect(parseTrafficLimitInput('1tb')).toBe(TIB)
    expect(parseTrafficLimitInput('1.5T')).toBe(Math.round(1.5 * TIB))
    expect(parseTrafficLimitInput('1425g')).toBe(1425 * GIB)
    expect(parseTrafficLimitInput('500')).toBe(500 * GIB)
    expect(parseTrafficLimitInput('512m')).toBe(512 * 1024 ** 2)
  })

  it('displays 1000g as GB, 1tb as TB, and 1425g as binary TB via formatBytes', () => {
    expect(formatBytes(parseTrafficLimitInput('1000g')!)).toBe('1000.00 GB')
    expect(formatBytes(parseTrafficLimitInput('1tb')!)).toBe('1.00 TB')
    expect(formatBytes(parseTrafficLimitInput('1425g')!)).toBe('1.39 TB')
  })

  it('rejects invalid limit strings', () => {
    expect(parseTrafficLimitInput('-10g')).toBeNull()
    expect(parseTrafficLimitInput('abc')).toBeNull()
    expect(parseTrafficLimitInput('100xx')).toBeNull()
  })

  it('formats stored byte limits back into concise editable strings', () => {
    expect(formatTrafficLimitInput(0)).toBe('')
    expect(formatTrafficLimitInput(1000 * GIB)).toBe('1000GB')
    expect(formatTrafficLimitInput(TIB)).toBe('1TB')
    expect(formatTrafficLimitInput(Math.round(1.5 * TIB))).toBe('1.5TB')
    expect(formatTrafficLimitInput(1425 * GIB)).toBe('1425GB')
  })
})
