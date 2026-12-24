// Panel-wide display timezone. All logs, traffic charts, latency charts, and
// subscription history render in Asia/Shanghai so timestamps stay consistent
// regardless of browser location. Server monthly quota resets remain UTC.
export const PANEL_TIMEZONE = 'Asia/Shanghai'

function toDate(value: string | number | Date | null | undefined): Date | null {
  if (value === null || value === undefined || value === '') return null
  const d = value instanceof Date ? value : new Date(value)
  return Number.isNaN(d.getTime()) ? null : d
}

export function resolveTimeZone(tz?: string): string {
  const trimmed = tz?.trim()
  if (!trimmed) return PANEL_TIMEZONE
  try {
    Intl.DateTimeFormat(undefined, { timeZone: trimmed })
    return trimmed
  } catch {
    return PANEL_TIMEZONE
  }
}

function formatParts(
  value: string | number | Date | null | undefined,
  options: Intl.DateTimeFormatOptions,
  tz?: string,
): Record<string, string> | null {
  const d = toDate(value)
  if (!d) return null
  const parts = new Intl.DateTimeFormat('zh-CN', {
    hour12: false,
    timeZone: resolveTimeZone(tz),
    ...options,
  }).formatToParts(d)
  const out: Record<string, string> = {}
  for (const part of parts) {
    if (part.type !== 'literal') out[part.type] = part.value
  }
  if (out.hour === '24') out.hour = '00'
  return out
}

export function formatTimeHM(value: string | number | Date | null | undefined, tz?: string): string {
  const p = formatParts(value, { hour: '2-digit', minute: '2-digit' }, tz)
  return p ? `${p.hour}:${p.minute}` : ''
}

export function formatTimeHMS(value: string | number | Date | null | undefined, tz?: string): string {
  const p = formatParts(value, { hour: '2-digit', minute: '2-digit', second: '2-digit' }, tz)
  return p ? `${p.hour}:${p.minute}:${p.second}` : ''
}

export function formatMonthDay(value: string | number | Date | null | undefined, tz?: string): string {
  const p = formatParts(value, { month: '2-digit', day: '2-digit' }, tz)
  return p ? `${p.month}/${p.day}` : ''
}

export function formatMonthDayDash(value: string | number | Date | null | undefined, tz?: string): string {
  const p = formatParts(value, { month: '2-digit', day: '2-digit' }, tz)
  return p ? `${p.month}-${p.day}` : ''
}

export function formatMonthDayHM(value: string | number | Date | null | undefined, tz?: string): string {
  const p = formatParts(value, { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' }, tz)
  return p ? `${p.month}-${p.day} ${p.hour}:${p.minute}` : ''
}

export function formatMonthDayHMS(value: string | number | Date | null | undefined, tz?: string): string {
  const p = formatParts(value, { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit' }, tz)
  return p ? `${p.month}-${p.day} ${p.hour}:${p.minute}:${p.second}` : ''
}

export function formatDateYMD(value: string | number | Date | null | undefined, tz?: string): string {
  const p = formatParts(value, { year: 'numeric', month: '2-digit', day: '2-digit' }, tz)
  return p ? `${p.year}-${p.month}-${p.day}` : ''
}

export function formatDateCN(value: string | number | Date | null | undefined, tz?: string): string {
  const d = toDate(value)
  if (!d) return ''
  return d.toLocaleDateString('zh-CN', { timeZone: resolveTimeZone(tz) })
}

export function formatDateWeekday(value: string | number | Date | null | undefined, tz?: string): string {
  const d = toDate(value)
  if (!d) return ''
  return d.toLocaleDateString('zh-CN', {
    timeZone: resolveTimeZone(tz),
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    weekday: 'short',
  })
}

export function formatDateTime(value: string | number | Date | null | undefined, tz?: string): string {
  const p = formatParts(
    value,
    { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', second: '2-digit' },
    tz,
  )
  return p ? `${p.year}-${p.month}-${p.day} ${p.hour}:${p.minute}:${p.second}` : ''
}

export function formatDateTimeHM(value: string | number | Date | null | undefined, tz?: string): string {
  const p = formatParts(
    value,
    { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' },
    tz,
  )
  return p ? `${p.year}/${p.month}/${p.day} ${p.hour}:${p.minute}` : ''
}
