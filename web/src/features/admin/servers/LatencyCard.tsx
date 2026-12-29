import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { RequestState } from '../../../components/RequestState'
import { Link } from 'react-router-dom'
import { getServerLatency } from '../../../lib/api'
import type { LatencyPoint, LatencySeries, LiveLatencyEvent, TrafficRange } from '../../../lib/types'
import { useForegroundQuery } from '../../../hooks/useForegroundQuery'
import { formatMonthDay, formatMonthDayHM, formatTimeHM, formatTimeHMS } from '../../../lib/time'
import { clientXToViewBoxX, useSvgChartSize } from './svgChart'

const LINE_PALETTE = [
  { color: '#3b82f6', dash: undefined },
  { color: '#10b981', dash: undefined },
  { color: '#f59e0b', dash: undefined },
  { color: '#8b5cf6', dash: undefined },
  { color: '#ef4444', dash: undefined },
  { color: '#06b6d4', dash: undefined },
  { color: '#ec4899', dash: undefined },
  { color: '#6366f1', dash: undefined },
]

const LATENCY_RANGE_OPTIONS: { value: TrafficRange; label: string }[] = [
  { value: '24h', label: '1天' },
  { value: '7d', label: '7天' },
  { value: '30d', label: '30天' },
]

const DAY_MS = 24 * 3600 * 1000

function rangeDurationMs(range: TrafficRange): number {
  if (range === '30d') return 30 * DAY_MS
  if (range === '7d') return 7 * DAY_MS
  return DAY_MS
}

function formatMs(ms: number): string {
  if (!Number.isFinite(ms) || ms < 0) return '超时'
  return `${ms < 10 ? ms.toFixed(1) : Math.round(ms)} ms`
}

function formatAxisTime(ts: number, range: TrafficRange): string {
  if (range === '7d' || range === '30d') {
    return formatMonthDay(ts)
  }
  return formatTimeHM(ts)
}

function formatTooltipTime(ts: number, range: TrafficRange): string {
  if (range === '7d' || range === '30d') {
    return formatMonthDayHM(ts)
  }
  return formatTimeHMS(ts)
}

function estimateTextPx(text: string): number {
  let px = 0
  for (let i = 0; i < text.length; i += 1) {
    px += text.charCodeAt(i) > 255 ? 12 : 7.2
  }
  return Math.ceil(px)
}

function LatencyChart({
  series,
  range,
  hiddenTaskIds,
}: {
  series: LatencySeries[]
  range: TrafficRange
  hiddenTaskIds: Set<number>
}) {
  const containerRef = useRef<HTMLDivElement>(null)
  const svgRef = useRef<SVGSVGElement>(null)
  const [hoverTime, setHoverTime] = useState<number | null>(null)

  const visibleSeries = useMemo(
    () => series.filter((s) => !hiddenTaskIds.has(s.task_id)),
    [series, hiddenTaskIds],
  )
  const hasChart = visibleSeries.some((s) => s.points.length > 0)
  const { width, height } = useSvgChartSize(svgRef, containerRef, 180, hasChart)

  const right = 14
  const top = 14
  const bottom = 28
  const chartH = Math.max(1, height - top - bottom)

  const geom = useMemo(() => {
    let minT = Infinity
    let maxT = -Infinity
    const okValues: number[] = []
    const parsed = visibleSeries.map((s, idx) => {
      const pts = s.points
        .map((p) => ({ ts: Date.parse(p.time), ms: p.latency_ms, loss: p.loss || p.latency_ms < 0 }))
        .filter((p) => Number.isFinite(p.ts))
      for (const p of pts) {
        if (p.ts < minT) minT = p.ts
        if (p.ts > maxT) maxT = p.ts
        if (!p.loss && p.ms >= 0) okValues.push(p.ms)
      }
      const origIdx = series.findIndex((item) => item.task_id === s.task_id)
      const style = LINE_PALETTE[(origIdx >= 0 ? origIdx : idx) % LINE_PALETTE.length]
      return { series: s, pts, style }
    })
    const fallbackLeft = 46
    if (!Number.isFinite(minT) || !Number.isFinite(maxT)) {
      return {
        parsed,
        left: fallbackLeft,
        chartW: Math.max(1, width - fallbackLeft - right),
        minT: 0,
        maxT: 1,
        maxMs: 10,
        x: () => fallbackLeft,
        y: () => top + chartH,
        gridLines: [] as { key: number; y: number; label: string }[],
        xLabels: [] as { key: number; x: number; text: string }[],
      }
    }
    if (maxT === minT) maxT = minT + 60_000

    // Use P98 so rare single-sample TCP retransmit spikes do not crush normal curves.
    okValues.sort((a, b) => a - b)
    const p98 = okValues.length > 0 ? okValues[Math.min(okValues.length - 1, Math.floor(okValues.length * 0.98))] : 10
    const maxMs = Math.max(10, Math.ceil(p98 * 1.15))

    const rawGridLabels = [0, 0.33, 0.66, 1].map((r) => `${Math.round(maxMs * (1 - r))} ms`)
    const maxLabelPx = rawGridLabels.reduce((acc, lbl) => Math.max(acc, estimateTextPx(lbl)), 0)
    const left = Math.max(46, Math.min(72, maxLabelPx + 10))
    const chartW = Math.max(1, width - left - right)

    const x = (ts: number) => left + ((ts - minT) / (maxT - minT)) * chartW
    const y = (ms: number) => Math.max(top, Math.min(top + chartH, top + chartH - (ms / maxMs) * chartH))
    const gridLines = [0, 0.33, 0.66, 1].map((r, i) => ({
      key: r,
      y: top + chartH * r,
      label: rawGridLabels[i],
    }))
    const xCount = width < 380 ? 3 : width > 720 ? 7 : 5
    const xLabels = Array.from({ length: xCount }, (_, i) => {
      const ratio = i / Math.max(1, xCount - 1)
      const ts = minT + (maxT - minT) * ratio
      return { key: i, x: left + chartW * ratio, text: formatAxisTime(ts, range) }
    })
    return { parsed, left, chartW, minT, maxT, maxMs, x, y, gridLines, xLabels }
  }, [visibleSeries, series, width, chartH, right, top, range])

  const left = geom.left
  const chartW = geom.chartW
  const hasAnyPoints = geom.parsed.some((p) => p.pts.length > 0)

  const handleMove = useCallback((clientX: number) => {
    const rect = svgRef.current?.getBoundingClientRect()
    if (!rect || rect.width <= 0 || !hasAnyPoints) return
    const plotX = clientXToViewBoxX(clientX, rect, width, height)
    const ratio = Math.max(0, Math.min(1, (plotX - left) / chartW))
    setHoverTime(geom.minT + (geom.maxT - geom.minT) * ratio)
  }, [hasAnyPoints, width, height, left, chartW, geom.minT, geom.maxT])

  const hoveredRows = useMemo(() => {
    if (hoverTime === null) return []
    return geom.parsed.map(({ series: s, pts, style }) => {
      if (pts.length === 0) return { s, style, pt: null as { ts: number; ms: number; loss: boolean } | null }
      let best = pts[0]
      let bestDist = Math.abs(pts[0].ts - hoverTime)
      for (let i = 1; i < pts.length; i += 1) {
        const d = Math.abs(pts[i].ts - hoverTime)
        if (d < bestDist) {
          best = pts[i]
          bestDist = d
        }
      }
      return { s, style, pt: best }
    })
  }, [hoverTime, geom.parsed])

  if (visibleSeries.length === 0) {
    return <div className="sh-port-empty">已隐藏全部监测项</div>
  }
  if (!hasAnyPoints) {
    return <div className="sh-port-empty">暂无延迟采样数据</div>
  }

  const hoverX = hoverTime !== null ? geom.x(hoverTime) : 0
  const maxRowPx = hoveredRows.reduce((acc, { s, pt }) => {
    const text = `${s.name}：${pt ? formatMs(pt.loss ? -1 : pt.ms) : '—'}`
    return Math.max(acc, estimateTextPx(text))
  }, 110)
  const tooltipW = Math.min(Math.max(140, maxRowPx + 34), Math.max(120, width - 12))
  const tooltipH = 26 + hoveredRows.length * 20
  const tooltipX = hoverX + 12 + tooltipW <= width - 4 ? hoverX + 12 : Math.max(4, hoverX - tooltipW - 12)
  const tooltipY = top + 4

  return (
    <div className="tr-chart sh-lat-chart" ref={containerRef}>
      <svg
        ref={svgRef}
        viewBox={`0 0 ${width} ${height}`}
        role="img"
        aria-label="节点延迟趋势图"
        onMouseMove={(e) => handleMove(e.clientX)}
        onMouseLeave={() => setHoverTime(null)}
        onTouchStart={(e) => {
          const touch = e.touches[0]
          if (touch) handleMove(touch.clientX)
        }}
        onTouchMove={(e) => {
          const touch = e.touches[0]
          if (touch) handleMove(touch.clientX)
        }}
        onTouchEnd={() => setHoverTime(null)}
        onTouchCancel={() => setHoverTime(null)}
      >
        {geom.gridLines.map((g) => (
          <g key={g.key}>
            <line x1={left} x2={width - right} y1={g.y} y2={g.y} className="tr-grid-line" />
            <text x={left - 6} y={g.y + 4} textAnchor="end" className="tr-axis-label">{g.label}</text>
          </g>
        ))}

        {geom.parsed.map(({ series: s, pts, style }) => {
          // Split into contiguous non-loss segments so packet loss creates visible gaps.
          // Isolated single-point segments render a dot because SVG <polyline> needs >= 2 points.
          const segments: { x: number; y: number }[][] = []
          let current: { x: number; y: number }[] = []
          for (const p of pts) {
            if (p.loss) {
              if (current.length > 0) {
                segments.push(current)
                current = []
              }
            } else {
              current.push({ x: geom.x(p.ts), y: geom.y(p.ms) })
            }
          }
          if (current.length > 0) segments.push(current)
          return (
            <g key={s.task_id}>
              {segments.map((seg, idx) =>
                seg.length === 1 ? (
                  <circle key={idx} cx={seg[0].x} cy={seg[0].y} r={2.4} fill={style.color} />
                ) : (
                  <polyline
                    key={idx}
                    points={seg.map((pt) => `${pt.x},${pt.y}`).join(' ')}
                    fill="none"
                    stroke={style.color}
                    strokeWidth={1.8}
                    strokeDasharray={style.dash}
                    strokeLinecap="round"
                    strokeLinejoin="round"
                  />
                ),
              )}
            </g>
          )
        })}

        {geom.xLabels.map((l) => (
          <text key={l.key} x={l.x} y={height - 8} textAnchor="middle" className="tr-axis-label">{l.text}</text>
        ))}

        {hoverTime !== null && hoveredRows.length > 0 && (
          <g className="tr-tooltip" pointerEvents="none">
            <line x1={hoverX} x2={hoverX} y1={top} y2={top + chartH} className="tr-crosshair" />
            {hoveredRows.map(({ s, style, pt }) =>
              pt && !pt.loss ? (
                <circle
                  key={s.task_id}
                  cx={geom.x(pt.ts)}
                  cy={geom.y(pt.ms)}
                  r={3.5}
                  fill={style.color}
                  stroke="var(--console-container)"
                  strokeWidth={2}
                />
              ) : null,
            )}
            <rect x={tooltipX} y={tooltipY} width={tooltipW} height={tooltipH} rx={8} className="tr-tooltip-box" />
            <text x={tooltipX + 10} y={tooltipY + 17} className="tr-tooltip-time">
              {formatTooltipTime(hoverTime, range)}
            </text>
            {hoveredRows.map(({ s, style, pt }, idx) => (
              <g key={s.task_id}>
                <circle cx={tooltipX + 13} cy={tooltipY + 33 + idx * 20} r={3} fill={style.color} />
                <text x={tooltipX + 21} y={tooltipY + 37 + idx * 20} className="tr-tooltip-value">
                  {s.name}：{pt ? formatMs(pt.loss ? -1 : pt.ms) : '—'}
                </text>
              </g>
            ))}
          </g>
        )}
      </svg>
    </div>
  )
}

export default function LatencyCard({
  serverId,
  liveLatency = null,
}: {
  serverId: number
  liveLatency?: LiveLatencyEvent | null
}) {
  const [range, setRange] = useState<TrafficRange>('24h')
  const [hiddenTaskIds, setHiddenTaskIds] = useState<Set<number>>(() => new Set())
  const [liveByTask, setLiveByTask] = useState<Record<number, LatencyPoint[]>>({})

  const { data, loading, error, refresh } = useForegroundQuery(useCallback((signal: AbortSignal) =>
    getServerLatency(serverId, range, signal), [serverId, range]), 60000)

  useEffect(() => {
    setLiveByTask({})
  }, [data, serverId, range])

  useEffect(() => {
    if (!liveLatency || liveLatency.server_id !== serverId || liveLatency.samples.length === 0) return
    setLiveByTask((prev) => {
      const next = { ...prev }
      for (const s of liveLatency.samples) {
        const ts = Date.parse(s.time)
        if (!Number.isFinite(ts)) continue
        const list = next[s.task_id] ? [...next[s.task_id]] : []
        const last = list[list.length - 1]
        if (last && Date.parse(last.time) >= ts) continue
        const isLoss = s.loss || s.latency_ms < 0
        list.push({
          time: s.time,
          latency_ms: isLoss ? -1 : Math.round(s.latency_ms * 10) / 10,
          loss: isLoss,
        })
        if (list.length > 240) list.splice(0, list.length - 240)
        next[s.task_id] = list
      }
      return next
    })
  }, [liveLatency, serverId])

  const series = useMemo(() => {
    const baseSeries = data?.series ?? []
    const spanMs = rangeDurationMs(range)
    return baseSeries.map((s) => {
      const extra = liveByTask[s.task_id]
      if (!extra || extra.length === 0) return s
      const lastBaseTs = s.points.length > 0 ? Date.parse(s.points[s.points.length - 1].time) : -Infinity
      const appended = extra.filter((p) => Date.parse(p.time) > lastBaseTs)
      if (appended.length === 0) return s
      const newestTs = Date.parse(appended[appended.length - 1].time)
      const cutoff = Number.isFinite(newestTs) ? newestTs - spanMs : -Infinity
      const combined = [...s.points, ...appended].filter((p) => Date.parse(p.time) >= cutoff)
      const newest = appended[appended.length - 1]
      return {
        ...s,
        latest_ms: newest.loss ? -1 : newest.latency_ms,
        sample_count: s.sample_count + appended.length,
        points: combined,
      }
    })
  }, [data, liveByTask, range])

  const toggleTask = (taskId: number) => {
    setHiddenTaskIds((prev) => {
      const next = new Set(prev)
      if (next.has(taskId)) next.delete(taskId)
      else next.add(taskId)
      return next
    })
  }

  return (
    <section className="sh-card" aria-label="延迟监测">
      <div className="sh-card-head">
        <h3>延迟监测</h3>
        <div className="sh-card-head-ops">
          <div className="sh-mini-range" role="tablist" aria-label="延迟监测时间范围">
            {LATENCY_RANGE_OPTIONS.map((opt) => (
              <button
                key={opt.value}
                type="button"
                role="tab"
                aria-selected={range === opt.value}
                className={`sh-mini-range-btn${range === opt.value ? ' is-active' : ''}`}
                onClick={() => setRange(opt.value)}
              >
                {opt.label}
              </button>
            ))}
          </div>
        </div>
      </div>

      <RequestState error={error} loading={loading && series.length === 0} hasData={series.length > 0} onRetry={refresh}>
        {series.length === 0 ? (
          <div className="sh-port-empty"><Link className="entity-link" to="/admin/settings">暂未配置延迟监测任务</Link></div>
        ) : (
          <>
            <div className="sh-lat-chips">
              {series.map((s, idx) => {
                const style = LINE_PALETTE[idx % LINE_PALETTE.length]
                const hidden = hiddenTaskIds.has(s.task_id)
                const isDown = s.sample_count > 0 && s.latest_ms < 0
                const displayMs = isDown ? -1 : (s.avg_ms > 0 ? s.avg_ms : s.latest_ms)
                const detailTitle = s.avg_ms > 0
                  ? `${s.name} (${s.type.toUpperCase()} · ${s.target})\n均值 ${formatMs(s.avg_ms)} · 最新 ${formatMs(s.latest_ms)} · 最小 ${formatMs(s.min_ms)} · 最大 ${formatMs(s.max_ms)} · 丢包 ${s.loss_rate.toFixed(1)}%`
                  : `${s.name} (${s.type.toUpperCase()} · ${s.target})`
                return (
                  <button
                    key={s.task_id}
                    type="button"
                    title={detailTitle}
                    aria-pressed={!hidden}
                    className={`sh-lat-chip${hidden ? ' is-hidden' : ''}`}
                    onClick={() => toggleTask(s.task_id)}
                  >
                    <i
                      className="sh-lat-dot"
                      style={{
                        background: hidden
                          ? 'var(--console-faint)'
                          : isDown
                            ? 'var(--console-error)'
                            : style.color,
                      }}
                    />
                    <span className="sh-lat-name">{s.name}</span>
                    <span className="sh-lat-val">{formatMs(displayMs)}</span>
                    {s.loss_rate > 0 && <span className="sh-lat-loss">{s.loss_rate.toFixed(1)}%</span>}
                  </button>
                )
              })}
            </div>
            <LatencyChart series={series} range={range} hiddenTaskIds={hiddenTaskIds} />
          </>
        )}
      </RequestState>
    </section>
  )
}
