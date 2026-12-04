import type { TrafficCalcMode, UserTrafficQuota } from '../lib/types'
import { formatBytes } from '../lib/util'

const CALC_MODE_LABEL: Record<TrafficCalcMode, string> = {
  both: '双向',
  download: '仅下行',
  max: '取大值',
}

function formatResetDate(iso?: string | null): string {
  if (!iso) return ''
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return ''
  const month = String(date.getMonth() + 1).padStart(2, '0')
  const day = String(date.getDate()).padStart(2, '0')
  return `${month}-${day}`
}

export function TrafficQuotaBar({ quota }: { quota: UserTrafficQuota }) {
  const pct = quota.limit > 0 ? Math.min(100, Math.round((quota.used / quota.limit) * 100)) : 0
  const modeLabel = CALC_MODE_LABEL[quota.calc_mode] ?? '双向'
  const resetLabel = quota.reset_day > 0
    ? `每月 ${quota.reset_day} 日重置${quota.next_reset ? ` · 下次 ${formatResetDate(quota.next_reset)}` : ''}`
    : '不重置'

  return (
    <div className={`quota-bar${quota.exceeded ? ' is-exceeded' : ''}`}>
      <div className="quota-bar-head">
        <span className="mono quota-bar-value">
          <strong>{formatBytes(quota.used)}</strong>
          <span className="faint"> / {formatBytes(quota.limit)}</span>
        </span>
        <span className="quota-bar-meta">
          <span>{modeLabel}</span>
          <span>{resetLabel}</span>
          {quota.exceeded && <span className="quota-bar-status">已超额</span>}
        </span>
      </div>
      <div className="quota-bar-track" role="progressbar" aria-label="流量限额用量" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100}>
        <div className="quota-bar-fill" style={{ width: `${pct}%` }} />
      </div>
    </div>
  )
}
