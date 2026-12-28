import { clsx, type ClassValue } from "clsx"
import { twMerge } from "tailwind-merge"
import { formatDateCN } from "./time"

/** Merge conditional class names, letting later Tailwind classes win. */
export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs))
}

const GO_DURATION_RE = /^\+?(?:(?:\d+(?:\.\d*)?|\.\d+)(?:ns|us|µs|μs|ms|s|m|h))+$/
const GO_DURATION_PART_RE = /(\d+(?:\.\d*)?|\.\d+)(ns|us|µs|μs|ms|s|m|h)/g
const GO_DURATION_SCALE: Record<string, number> = {
  ns: 1e-9, us: 1e-6, 'µs': 1e-6, 'μs': 1e-6, ms: 1e-3, s: 1, m: 60, h: 3600,
}

/** Validates the Go duration syntax sing-box accepts (duration strings). */
export function validateGoDuration(value: unknown): string | undefined {
  const text = typeof value === 'string' ? value.trim() : ''
  if (!text) return undefined
  if (!GO_DURATION_RE.test(text)) return '请输入时长，例如 300ms'
  let seconds = 0
  for (const match of text.matchAll(GO_DURATION_PART_RE)) {
    seconds += Number(match[1]) * (GO_DURATION_SCALE[match[2]] ?? 0)
  }
  return seconds > 0 ? undefined : '时长必须大于 0，例如 300ms'
}

export function formatBytes(n: number): string {
  if (!Number.isFinite(n) || !n || n <= 0) return '0 B'
  const units = ['B', 'KB', 'MB', 'GB', 'TB', 'PB']
  const i = Math.min(units.length - 1, Math.max(0, Math.floor(Math.log(n) / Math.log(1024))))
  const v = n / Math.pow(1024, i)
  return `${v.toFixed(i === 0 ? 0 : 2)} ${units[i]}`
}

const TRAFFIC_LIMIT_RE = /^(\d+(?:\.\d+)?)\s*(b|k|kb|kib|m|mb|mib|g|gb|gib|t|tb|tib|p|pb|pib)?$/i
const BINARY_UNIT_BYTES: Record<string, number> = {
  b: 1,
  k: 1024,
  kb: 1024,
  kib: 1024,
  m: 1024 ** 2,
  mb: 1024 ** 2,
  mib: 1024 ** 2,
  g: 1024 ** 3,
  gb: 1024 ** 3,
  gib: 1024 ** 3,
  t: 1024 ** 4,
  tb: 1024 ** 4,
  tib: 1024 ** 4,
  p: 1024 ** 5,
  pb: 1024 ** 5,
  pib: 1024 ** 5,
}

/**
 * Parses a human-entered traffic limit such as "1000g", "1tb", "1425G", or "500"
 * into binary (base-1024) bytes. Empty or 0 returns 0 (unlimited); bare numbers
 * default to GB; invalid input returns null.
 */
export function parseTrafficLimitInput(raw: string): number | null {
  const trimmed = raw.trim()
  if (trimmed === '') return 0
  const match = TRAFFIC_LIMIT_RE.exec(trimmed)
  if (!match) return null
  const value = Number(match[1])
  if (!Number.isFinite(value) || value < 0) return null
  if (value === 0) return 0
  const unitKey = (match[2] ?? 'gb').toLowerCase()
  const scale = BINARY_UNIT_BYTES[unitKey]
  if (!scale) return null
  const bytes = Math.round(value * scale)
  return Number.isSafeInteger(bytes) ? bytes : null
}

/** Formats stored byte limits back into a concise editable string like "1TB" or "1425GB". */
export function formatTrafficLimitInput(bytes?: number): string {
  if (!bytes || !Number.isFinite(bytes) || bytes <= 0) return ''
  const KB = 1024
  const MB = KB * 1024
  const GB = MB * 1024
  const TB = GB * 1024
  if (bytes >= TB) {
    if (Math.round(bytes * 100) % TB === 0) return `${Number((bytes / TB).toFixed(2))}TB`
    if (bytes % GB === 0) return `${bytes / GB}GB`
    return `${Number((bytes / TB).toFixed(2))}TB`
  }
  if (bytes >= GB) return `${Number((bytes / GB).toFixed(2))}GB`
  if (bytes >= MB) return `${Number((bytes / MB).toFixed(2))}MB`
  if (bytes >= KB) return `${Number((bytes / KB).toFixed(2))}KB`
  return `${Math.round(bytes)}B`
}

// randomHex returns a cryptographically-random hex string of 2*bytes chars.
export function randomHex(bytes: number): string {
  const a = new Uint8Array(bytes)
  crypto.getRandomValues(a)
  return Array.from(a, (b) => b.toString(16).padStart(2, '0')).join('')
}

// randomUUID returns a random UUIDv4 string.
export function randomUUID(): string {
  if (crypto.randomUUID) return crypto.randomUUID()
  const a = new Uint8Array(16)
  crypto.getRandomValues(a)
  a[6] = (a[6] & 0x0f) | 0x40
  a[8] = (a[8] & 0x3f) | 0x80
  const h = Array.from(a, (b) => b.toString(16).padStart(2, '0'))
  return `${h.slice(0, 4).join('')}-${h.slice(4, 6).join('')}-${h.slice(6, 8).join('')}-${h.slice(8, 10).join('')}-${h.slice(10, 16).join('')}`
}

// randomBase64 returns a standard-base64 string of `bytes` random bytes — used
// for Shadowsocks 2022 keys (16 or 32 bytes for the aes-128 / aes-256 methods).
export function randomBase64(bytes: number): string {
  const a = new Uint8Array(bytes)
  crypto.getRandomValues(a)
  let s = ''
  for (const b of a) s += String.fromCharCode(b)
  return btoa(s)
}

export const SHADOWSOCKS_METHODS = [
  '2022-blake3-aes-128-gcm',
  '2022-blake3-aes-256-gcm',
  '2022-blake3-chacha20-poly1305',
  'aes-128-gcm',
  'aes-256-gcm',
  'chacha20-ietf-poly1305',
] as const

// ss2022KeyLen returns the required key length (bytes) for an SS2022 method, or 0.
export function ss2022KeyLen(method: string): number {
  if (method === '2022-blake3-aes-128-gcm') return 16
  if (method === '2022-blake3-aes-256-gcm' || method === '2022-blake3-chacha20-poly1305') return 32
  return 0
}

// isValidSS2022Key reports whether key is a valid standard-base64 key of the
// byte length required by an SS2022 method. Returns true for non-SS2022 methods.
export function isValidSS2022Key(method: string, key: string): boolean {
  const n = ss2022KeyLen(method)
  if (n === 0) return true
  if (!key || !/^[A-Za-z0-9+/]+=*$/.test(key) || key.length % 4 !== 0) return false
  try {
    return atob(key).length === n
  } catch {
    return false
  }
}

// copyToClipboard copies text, falling back to execCommand for non-secure
// (plain http, non-localhost) contexts where navigator.clipboard is unavailable.
export async function copyToClipboard(text: string): Promise<void> {
  // The async Clipboard API can reject even when present (document not focused,
  // permissions policy, iOS quirks), so always fall back to execCommand rather
  // than only when the API is missing.
  if (navigator.clipboard && window.isSecureContext) {
    try {
      await navigator.clipboard.writeText(text)
      return
    } catch {
      // fall through to the legacy path
    }
  }
  const ta = document.createElement('textarea')
  const previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : null
  ta.value = text
  ta.setAttribute('readonly', '')
  ta.style.position = 'fixed'
  ta.style.top = '0'
  ta.style.left = '0'
  ta.style.opacity = '0'
  // Keep the fallback inside the active Radix focus scope. A textarea under
  // body would immediately lose focus to an open dialog before copying.
  const container = previousFocus?.closest('[role="dialog"], [role="alertdialog"]') ?? document.body
  container.appendChild(ta)
  try {
    ta.focus()
    ta.select()
    ta.setSelectionRange(0, ta.value.length) // iOS needs an explicit range
    if (!document.execCommand('copy')) {
      throw new Error('execCommand copy rejected')
    }
  } finally {
    ta.remove()
    previousFocus?.focus({ preventScroll: true })
  }
}

// formatDuration renders a seconds count as a compact 天/小时/分 string.
export function formatDuration(sec: number): string {
  if (!sec || sec < 0) return '—'
  const d = Math.floor(sec / 86400)
  const h = Math.floor((sec % 86400) / 3600)
  const m = Math.floor((sec % 3600) / 60)
  if (d > 0) return `${d} 天 ${h} 小时`
  if (h > 0) return `${h} 小时 ${m} 分`
  return `${m} 分`
}

// relativeTime renders a past timestamp as 刚刚 / N 分钟前 / N 小时前 / N 天前,
// falling back to a date for anything older than 30 days.
export function relativeTime(value: string | null | undefined, now: number = Date.now()): string {
  if (!value) return '—'
  const t = new Date(value).getTime()
  if (!Number.isFinite(t) || t <= 0) return '—'
  const seconds = Math.max(0, Math.floor((now - t) / 1000))
  if (seconds < 60) return '刚刚'
  if (seconds < 3600) return `${Math.floor(seconds / 60)} 分钟前`
  if (seconds < 86400) return `${Math.floor(seconds / 3600)} 小时前`
  if (seconds < 30 * 86400) return `${Math.floor(seconds / 86400)} 天前`
  return formatDateCN(t)
}

// daysUntil returns whole days until a timestamp (negative when past), or null.
export function daysUntil(value: string | null | undefined, now: number = Date.now()): number | null {
  if (!value) return null
  const t = new Date(value).getTime()
  if (!Number.isFinite(t)) return null
  return Math.floor((t - now) / 86400000)
}

// toCSV serializes rows with RFC 4180 quoting and a BOM so Excel keeps UTF-8.
export function toCSV(rows: (string | number)[][]): string {
  const escape = (cell: string | number) => {
    const text = String(cell)
    return /[",\n\r]/.test(text) ? `"${text.replace(/"/g, '""')}"` : text
  }
  return '\uFEFF' + rows.map((row) => row.map(escape).join(',')).join('\r\n')
}
