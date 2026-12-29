import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { RequestState } from '../../../components/RequestState'
import { Link } from 'react-router-dom'
import { getServerLatency } from '../../../lib/api'
import type { LatencyPoint, LatencySeries, LiveLatencyEvent, TrafficRange } from '../../../lib/types'
import { useForegroundQuery } from '../../../hooks/useForegroundQuery'
import { formatMonthDay, formatMonthDayHM, formatTimeHM } from '../../../lib/time'
import { clientXToViewBoxX, useSvgChartSize } from './svgChart'

const LINE_PALETTE = [
  { color: '#2563eb' },
  { color: '#059669' },
  { color: '#d97706' },
  { color: '#7c3aed' },
  { color: '#dc2626' },
  { color: '#0891b2' },
  { color: '#db2777' },
  { color: '#4f46e5' },
]

const LATENCY_RANGE_OPTIONS: { value: TrafficRange; label: string }[] = [
  { value: '24h', label: '1天' },
  { value: '7d', label: '7天' },
  { value: '30d', label: '30天' },
]

// Asia/Shanghai is fixed UTC+8 with no DST, matching PANEL_TIMEZONE.
const SHANGHAI_OFFSET_MS = 8 * 3600 * 1000
const MIN_MS = 60 * 1000
const HOUR_MS = 60 * MIN_MS
const DAY_MS = 24 * HOUR_MS

function rangeDurationMs(range: TrafficRange): number {
  if (range === '30d') return 30 * DAY_MS
  if (range === '7d') return 7 * DAY_MS
  return DAY_MS
}

function formatMs(ms: number): string {
  if (!Number.isFinite(ms) || ms < 0) return '断线'
  return `${ms < 10 ? ms.toFixed(1) : Math.round(ms)} ms`
}

function formatLossRate(rate: number): string {
  if (rate >= 99.95) return '100%'
  return rate < 10 ? `${rate.toFixed(1)}%` : `${Math.round(rate)}%`
}

function formatTooltipTime(ts: number, spanMs: number): string {
  if (spanMs > 2 * DAY_MS) {
    return formatMonthDayHM(ts)
  }
  return formatTimeHM(ts)
}

function estimateTextPx(text: string): number {
  let px = 0
  for (let i = 0; i < text.length; i += 1) {
    px += text.charCodeAt(i) > 255 ? 12 : 7.2
  }
  return Math.ceil(px)
}

function sortedQuantile(sorted: number[], q: number): number {
  if (sorted.length === 0) return 0
  if (sorted.length === 1) return sorted[0]
  const pos = q * (sorted.length - 1)
  const lo = Math.floor(pos)
  const hi = Math.ceil(pos)
  if (lo === hi) return sorted[lo]
  return sorted[lo] + (sorted[hi] - sorted[lo]) * (pos - lo)
}

// Computes clean rounded Y-axis bounds. When all samples sit comfortably above
// 0 ms (e.g. 135-220 ms), lifts the baseline to a clean floor (100 ms) so
// jitter and spikes fill the plot instead of sitting in a thin band at the top.
function niceYAxis(rawMin: number, rawMax: number): { minMs: number; maxMs: number; ticks: number[] } {
  const safeMax = Number.isFinite(rawMax) && rawMax > 0 ? rawMax : 10
  const safeMin = Number.isFinite(rawMin) && rawMin >= 0 ? rawMin : 0
  const liftFloor = safeMin >= 40 && safeMax > safeMin
  const targetSteps = [5, 10, 20, 25, 50, 100, 150, 200, 250, 500, 1000]

  if (!liftFloor) {
    const paddedMax = Math.max(10, safeMax * 1.12)
    const rawStep = paddedMax / 3
    const step = targetSteps.find((s) => s >= rawStep) ?? Math.ceil(rawStep / 500) * 500
    const count = paddedMax > step * 3 ? 4 : 3
    const ticks: number[] = []
    for (let i = 0; i <= count; i += 1) ticks.push(step * i)
    return { minMs: 0, maxMs: step * count, ticks }
  }

  const spread = Math.max(20, safeMax - safeMin)
  const paddedMin = Math.max(0, safeMin - spread * 0.25)
  const paddedMax = safeMax + spread * 0.22
  const rawStep = (paddedMax - paddedMin) / 3
  const step = targetSteps.find((s) => s >= rawStep) ?? Math.ceil(rawStep / 500) * 500
  const minMs = Math.floor(paddedMin / step) * step
  let maxMs = Math.ceil(paddedMax / step) * step
  if (maxMs - minMs < step * 2) maxMs = minMs + step * 3
  const ticks: number[] = []
  for (let v = minMs; v <= maxMs + 0.001; v += step) {
    ticks.push(Math.round(v))
  }
  return { minMs, maxMs, ticks }
}

interface AxisTick {
  ts: number
  x: number
  text: string
  isMidnight: boolean
}

function buildXAxisTicks(
  minT: number,
  maxT: number,
  left: number,
  chartW: number,
): { major: AxisTick[]; minorX: number[] } {
  const span = maxT - minT
  if (span <= 0 || chartW <= 0) return { major: [], minorX: [] }

  const minLabelGap = span > 2 * DAY_MS ? 46 : 42
  const maxLabels = Math.max(3, Math.floor(chartW / minLabelGap))

  const candidates =
    span > 14 * DAY_MS
      ? [2 * DAY_MS, 3 * DAY_MS, 4 * DAY_MS, 5 * DAY_MS, 6 * DAY_MS, 10 * DAY_MS]
      : span > 2 * DAY_MS
        ? [12 * HOUR_MS, DAY_MS, 2 * DAY_MS]
        : [
            2 * MIN_MS,
            5 * MIN_MS,
            10 * MIN_MS,
            15 * MIN_MS,
            30 * MIN_MS,
            HOUR_MS,
            2 * HOUR_MS,
            3 * HOUR_MS,
            4 * HOUR_MS,
            6 * HOUR_MS,
          ]

  let stepMs = candidates[candidates.length - 1]
  for (const cand of candidates) {
    if (span / cand <= maxLabels) {
      stepMs = cand
      break
    }
  }

  const xOf = (ts: number) => left + ((ts - minT) / span) * chartW
  const edgePad = 14
  const showDateMode = span > 2 * DAY_MS

  const firstMajor = Math.ceil((minT + SHANGHAI_OFFSET_MS) / stepMs) * stepMs - SHANGHAI_OFFSET_MS
  const major: AxisTick[] = []
  for (let ts = firstMajor; ts <= maxT; ts += stepMs) {
    const x = xOf(ts)
    if (x < left + edgePad || x > left + chartW - edgePad) continue
    const isMidnight = ((ts + SHANGHAI_OFFSET_MS) % DAY_MS) === 0
    // On sub-2d views, replace 00:00 with MM/DD (e.g. 12/29) so day boundaries stand out.
    const text = showDateMode
      ? (stepMs === 12 * HOUR_MS && !isMidnight ? '12:00' : formatMonthDay(ts))
      : (isMidnight && span >= 6 * HOUR_MS ? formatMonthDay(ts) : formatTimeHM(ts))
    major.push({ ts, x, text, isMidnight })
  }

  const minorStepMs =
    span > 14 * DAY_MS
      ? DAY_MS
      : span > 2 * DAY_MS
        ? 12 * HOUR_MS
        : stepMs >= 2 * HOUR_MS
          ? HOUR_MS
          : stepMs / 2

  const minorX: number[] = []
  if (minorStepMs > 0 && minorStepMs < stepMs) {
    const majorSet = new Set(major.map((m) => m.ts))
    const firstMinor = Math.ceil((minT + SHANGHAI_OFFSET_MS) / minorStepMs) * minorStepMs - SHANGHAI_OFFSET_MS
    for (let ts = firstMinor; ts <= maxT; ts += minorStepMs) {
      if (majorSet.has(ts)) continue
      const x = xOf(ts)
      if (x >= left && x <= left + chartW) {
        minorX.push(x)
      }
    }
  }

  return { major, minorX }
}

interface ParsedPoint {
  ts: number
  ms: number
  minMs: number
  maxMs: number
  p25Ms: number
  p75Ms: number
  loss: boolean
  lossRate: number
}

function buildRibbonPath(
  seg: ParsedPoint[],
  xOf: (ts: number) => number,
  yOf: (ms: number) => number,
  upper: 'maxMs' | 'p75Ms',
  lower: 'minMs' | 'p25Ms',
): string {
  const topPts = seg.map((p) => `${xOf(p.ts).toFixed(1)},${yOf(p[upper]).toFixed(1)}`)
  const botPts = [...seg].reverse().map((p) => `${xOf(p.ts).toFixed(1)},${yOf(p[lower]).toFixed(1)}`)
  return `M${topPts[0]} L${topPts.slice(1).join(' L')} L${botPts.join(' L')} Z`
}

interface OutageBridge {
  x1: number
  y1: number
  x2: number
  y2: number
}

function LatencyChart({
  series,
  windowStartMs,
  windowEndMs,
  bucketSec,
  hiddenTaskIds,
  zoomWindow,
  onZoomChange,
}: {
  series: LatencySeries[]
  windowStartMs: number | null
  windowEndMs: number | null
  bucketSec?: number
  hiddenTaskIds: Set<number>
  zoomWindow: [number, number] | null
  onZoomChange: (next: [number, number] | null) => void
}) {
  const gradPrefix = useId().replace(/:/g, '')
  const containerRef = useRef<HTMLDivElement>(null)
  const svgRef = useRef<SVGSVGElement>(null)
  const [hoverTime, setHoverTime] = useState<number | null>(null)
  const [brush, setBrush] = useState<{ startX: number; curX: number } | null>(null)

  const visibleSeries = useMemo(
    () => series.filter((s) => !hiddenTaskIds.has(s.task_id)),
    [series, hiddenTaskIds],
  )
  const hasChart = visibleSeries.some((s) => s.points.length > 0)
  const { width, height } = useSvgChartSize(svgRef, containerRef, 180, hasChart)

  const right = 10
  const top = 10
  const bottom = 26
  const chartH = Math.max(1, height - top - bottom)

  const geom = useMemo(() => {
    let dataMinT = Infinity
    let dataMaxT = -Infinity
    const allParsed = visibleSeries.map((s, idx) => {
      const pts: ParsedPoint[] = s.points
        .map((p) => {
          const isLoss = p.loss || p.latency_ms < 0
          const rate = typeof p.loss_rate === 'number' ? p.loss_rate : (isLoss ? 100 : 0)
          const ms = isLoss ? -1 : p.latency_ms
          const minMs = isLoss ? -1 : (typeof p.min_ms === 'number' && p.min_ms >= 0 ? p.min_ms : ms)
          const maxMs = isLoss ? -1 : (typeof p.max_ms === 'number' && p.max_ms >= 0 ? p.max_ms : ms)
          const p25Ms = isLoss ? -1 : (typeof p.p25_ms === 'number' && p.p25_ms >= 0 ? p.p25_ms : minMs)
          const p75Ms = isLoss ? -1 : (typeof p.p75_ms === 'number' && p.p75_ms >= 0 ? p.p75_ms : maxMs)
          return {
            ts: Date.parse(p.time),
            ms,
            minMs,
            maxMs,
            p25Ms,
            p75Ms,
            loss: isLoss,
            lossRate: rate,
          }
        })
        .filter((p) => Number.isFinite(p.ts))
      for (const p of pts) {
        if (p.ts < dataMinT) dataMinT = p.ts
        if (p.ts > dataMaxT) dataMaxT = p.ts
      }
      const origIdx = series.findIndex((item) => item.task_id === s.task_id)
      const style = LINE_PALETTE[(origIdx >= 0 ? origIdx : idx) % LINE_PALETTE.length]
      return { series: s, pts, style }
    })

    const fallbackLeft = 48
    let minT = zoomWindow ? zoomWindow[0] : (windowStartMs ?? dataMinT)
    let maxT = zoomWindow ? zoomWindow[1] : (windowEndMs ?? dataMaxT)
    if (!Number.isFinite(minT) || !Number.isFinite(maxT)) {
      return {
        parsed: allParsed,
        left: fallbackLeft,
        chartW: Math.max(1, width - fallbackLeft - right),
        minT: 0,
        maxT: 1,
        span: 1,
        minMs: 0,
        maxMs: 10,
        bucketMs: 60_000,
        x: () => fallbackLeft,
        y: () => top + chartH,
        gridLines: [] as { key: number; y: number; label: string }[],
        xTicks: { major: [] as AxisTick[], minorX: [] as number[] },
      }
    }
    if (!zoomWindow) {
      if (Number.isFinite(dataMinT) && dataMinT < minT) minT = dataMinT
      if (Number.isFinite(dataMaxT) && dataMaxT > maxT) maxT = dataMaxT
    }
    if (maxT <= minT) maxT = minT + 60_000

    const span = maxT - minT
    const defaultBucketMs = Math.max(60_000, span / 180)
    const bucketMs = bucketSec && bucketSec > 0 ? bucketSec * 1000 : defaultBucketMs

    // Filter points to visible window (with 1-bucket margin so edges connect cleanly).
    // Compute robust Y-axis bounds from P25/median/P75 quantiles so single-sample
    // TCP SYN retransmit spikes (e.g. 1180 ms) do not squash normal 130-170 ms lines.
    const padMs = bucketMs * 1.5
    const lowVals: number[] = []
    const highVals: number[] = []
    const parsed = allParsed.map(({ series: s, pts, style }) => {
      const inView = zoomWindow
        ? pts.filter((p) => p.ts >= minT - padMs && p.ts <= maxT + padMs)
        : pts
      for (const p of inView) {
        if (!p.loss && p.ms >= 0) {
          lowVals.push(p.p25Ms)
          highVals.push(Math.max(p.ms, p.p75Ms))
        }
      }
      return { series: s, pts: inView, style }
    })

    lowVals.sort((a, b) => a - b)
    highVals.sort((a, b) => a - b)
    const robustMin = lowVals.length > 0 ? sortedQuantile(lowVals, 0.02) : 0
    const robustMax = highVals.length > 0 ? sortedQuantile(highVals, 0.98) : 10

    const { minMs, maxMs, ticks } = niceYAxis(robustMin, robustMax)
    const yRange = Math.max(1, maxMs - minMs)

    // Size left margin dynamically from the widest Y-axis label so 4-digit values never clip.
    const maxLabelPx = ticks.reduce((acc, val) => Math.max(acc, estimateTextPx(`${val} ms`)), 0)
    const left = Math.max(48, Math.min(72, maxLabelPx + 12))
    const chartW = Math.max(1, width - left - right)

    const x = (ts: number) => left + ((ts - minT) / span) * chartW
    const y = (ms: number) => top + chartH - ((ms - minMs) / yRange) * chartH

    const gridLines = ticks.map((val) => ({
      key: val,
      y: y(val),
      label: `${val} ms`,
    }))

    const xTicks = buildXAxisTicks(minT, maxT, left, chartW)

    return {
      parsed,
      left,
      chartW,
      minT,
      maxT,
      span,
      minMs,
      maxMs,
      bucketMs,
      x,
      y,
      gridLines,
      xTicks,
    }
  }, [visibleSeries, series, windowStartMs, windowEndMs, bucketSec, zoomWindow, width, chartH, right, top])

  const left = geom.left
  const chartW = geom.chartW

  const hasAnyPoints = geom.parsed.some((p) => p.pts.length > 0)

  const clientXToPlotX = useCallback((clientX: number): number | null => {
    const rect = svgRef.current?.getBoundingClientRect()
    if (!rect || rect.width <= 0 || !hasAnyPoints) return null
    const plotX = clientXToViewBoxX(clientX, rect, width, height)
    return Math.max(left, Math.min(left + chartW, plotX))
  }, [hasAnyPoints, width, height, left, chartW])

  const plotXToTime = useCallback((plotX: number) => {
    const ratio = Math.max(0, Math.min(1, (plotX - left) / chartW))
    return geom.minT + geom.span * ratio
  }, [left, chartW, geom.minT, geom.span])

  const handleMove = useCallback((clientX: number) => {
    const px = clientXToPlotX(clientX)
    if (px === null) return
    if (brush) {
      setBrush((prev) => (prev ? { ...prev, curX: px } : null))
      return
    }
    setHoverTime(plotXToTime(px))
  }, [clientXToPlotX, plotXToTime, brush])

  const handleMouseDown = useCallback((clientX: number) => {
    const px = clientXToPlotX(clientX)
    if (px === null) return
    setHoverTime(null)
    setBrush({ startX: px, curX: px })
  }, [clientXToPlotX])

  const commitBrush = useCallback(() => {
    if (!brush) return
    const dx = Math.abs(brush.curX - brush.startX)
    if (dx >= 12) {
      const t1 = plotXToTime(Math.min(brush.startX, brush.curX))
      const t2 = plotXToTime(Math.max(brush.startX, brush.curX))
      if (t2 - t1 >= 5 * MIN_MS) {
        onZoomChange([t1, t2])
      }
    }
    setBrush(null)
  }, [brush, plotXToTime, onZoomChange])

  const hoveredRows = useMemo(() => {
    if (hoverTime === null || brush) return []
    return geom.parsed.map(({ series: s, pts, style }) => {
      if (pts.length === 0) return { s, style, pt: null as ParsedPoint | null }
      const snapLimit = Math.max(geom.bucketMs * 2, (s.interval_sec || 60) * 2500)
      let best = pts[0]
      let bestDist = Math.abs(pts[0].ts - hoverTime)
      for (let i = 1; i < pts.length; i += 1) {
        const d = Math.abs(pts[i].ts - hoverTime)
        if (d < bestDist) {
          best = pts[i]
          bestDist = d
        }
      }
      if (bestDist > snapLimit) return { s, style, pt: null as ParsedPoint | null }
      return { s, style, pt: best }
    })
  }, [hoverTime, brush, geom.parsed, geom.bucketMs])

  if (visibleSeries.length === 0) {
    return <div className="sh-port-empty">已隐藏全部监测项</div>
  }
  if (!hasAnyPoints) {
    return <div className="sh-port-empty">暂无延迟采样数据</div>
  }

  const hoverX = hoverTime !== null ? geom.x(hoverTime) : 0
  const maxRowTextPx = hoveredRows.reduce((maxPx, { s, pt }) => {
    const valStr = !pt
      ? '—'
      : pt.loss
        ? '断线'
        : `${formatMs(pt.ms)}${pt.maxMs - pt.minMs >= 1 ? ` (${Math.round(pt.minMs)}–${Math.round(pt.maxMs)})` : ''}${pt.lossRate > 0 ? ` · 丢包 ${formatLossRate(pt.lossRate)}` : ''}`
    return Math.max(maxPx, estimateTextPx(`${s.name}：${valStr}`))
  }, 100)
  const tooltipW = Math.min(Math.max(150, maxRowTextPx + 34), Math.max(136, width - 8))
  const tooltipH = 26 + hoveredRows.length * 20
  const tooltipX = hoverX + 12 + tooltipW <= width - 4 ? hoverX + 12 : Math.max(4, hoverX - tooltipW - 12)
  const tooltipY = top + 4
  const baselineY = top + chartH
  const isSingleSeries = geom.parsed.length === 1

  return (
    <div className="tr-chart sh-lat-chart" ref={containerRef}>
      <svg
        ref={svgRef}
        viewBox={`0 0 ${width} ${height}`}
        role="img"
        aria-label="节点延迟趋势图"
        onMouseDown={(e) => {
          if (e.button === 0) handleMouseDown(e.clientX)
        }}
        onMouseMove={(e) => handleMove(e.clientX)}
        onMouseUp={commitBrush}
        onMouseLeave={() => {
          setHoverTime(null)
          if (brush) commitBrush()
        }}
        onDoubleClick={() => {
          if (zoomWindow) onZoomChange(null)
        }}
        onTouchMove={(e) => {
          const touch = e.touches[0]
          if (touch) handleMove(touch.clientX)
        }}
      >
        <defs>
          <clipPath id={`${gradPrefix}-clip`}>
            <rect x={left} y={top} width={chartW} height={chartH} />
          </clipPath>
          {geom.parsed.map(({ series: s, style }) => (
            <linearGradient key={s.task_id} id={`${gradPrefix}-g-${s.task_id}`} x1="0" y1="0" x2="0" y2="1">
              <stop offset="0%" stopColor={style.color} stopOpacity={0.09} />
              <stop offset="100%" stopColor={style.color} stopOpacity={0} />
            </linearGradient>
          ))}
        </defs>

        {/* Horizontal Y gridlines */}
        {geom.gridLines.map((g) => (
          <g key={g.key}>
            <line x1={left} x2={width - right} y1={g.y} y2={g.y} className="tr-grid-line" />
            <text x={left - 7} y={g.y + 4} textAnchor="end" className="tr-axis-label">{g.label}</text>
          </g>
        ))}

        {/* Vertical X gridlines & bottom ticks */}
        {geom.xTicks.major.map((t) => (
          <g key={t.ts}>
            <line x1={t.x} x2={t.x} y1={top} y2={baselineY} className="sh-lat-vgrid" />
            <line x1={t.x} x2={t.x} y1={baselineY} y2={baselineY + 4} className="sh-lat-tick" />
            <text x={t.x} y={height - 6} textAnchor="middle" className="tr-axis-label">{t.text}</text>
          </g>
        ))}
        {geom.xTicks.minorX.map((mx, idx) => (
          <line
            key={idx}
            x1={mx}
            x2={mx}
            y1={baselineY}
            y2={baselineY + 2.5}
            className="sh-lat-tick is-minor"
          />
        ))}

        <g clipPath={`url(#${gradPrefix}-clip)`}>
          {/* SmokePing-style dual-layer jitter bands + median polylines + dashed outage bridges */}
          {geom.parsed.map(({ series: s, pts, style }) => {
            const gapLimit = Math.max(geom.bucketMs * 3, (s.interval_sec || 60) * 3500)
            const clampY = (ms: number) => Math.max(top, Math.min(baselineY, geom.y(ms)))
            const segments: ParsedPoint[][] = []
            const bridges: OutageBridge[] = []
            let current: ParsedPoint[] = []
            let prevTs = -Infinity
            let lossRunStartTs: number | null = null
            let lossRunEndTs: number | null = null
            let lastOkPoint: ParsedPoint | null = null

            for (const p of pts) {
              if (p.loss) {
                if (current.length > 0) {
                  lastOkPoint = current[current.length - 1]
                  segments.push(current)
                  current = []
                }
                if (lossRunStartTs === null) lossRunStartTs = p.ts
                lossRunEndTs = p.ts
                prevTs = p.ts
                continue
              }
              if (lossRunStartTs !== null) {
                if (lastOkPoint) {
                  bridges.push({
                    x1: geom.x(lastOkPoint.ts),
                    y1: clampY(lastOkPoint.ms),
                    x2: geom.x(p.ts),
                    y2: clampY(p.ms),
                  })
                } else {
                  bridges.push({
                    x1: geom.x(lossRunStartTs),
                    y1: clampY(p.ms),
                    x2: geom.x(p.ts),
                    y2: clampY(p.ms),
                  })
                }
                lossRunStartTs = null
                lossRunEndTs = null
              } else if (current.length > 0 && p.ts - prevTs > gapLimit) {
                lastOkPoint = current[current.length - 1]
                segments.push(current)
                current = []
              }
              current.push(p)
              prevTs = p.ts
            }
            if (current.length > 0) segments.push(current)
            // Handle ongoing trailing outage or 100%-loss series.
            if (lossRunStartTs !== null && lossRunEndTs !== null) {
              if (lastOkPoint) {
                bridges.push({
                  x1: geom.x(lastOkPoint.ts),
                  y1: clampY(lastOkPoint.ms),
                  x2: geom.x(lossRunEndTs),
                  y2: clampY(lastOkPoint.ms),
                })
              } else {
                const midY = top + chartH / 2
                bridges.push({
                  x1: geom.x(lossRunStartTs),
                  y1: midY,
                  x2: Math.max(geom.x(lossRunStartTs) + 6, geom.x(lossRunEndTs)),
                  y2: midY,
                })
              }
            }

            return (
              <g key={s.task_id}>
                {segments.map((seg, idx) => {
                  if (seg.length === 1) {
                    return <circle key={idx} cx={geom.x(seg[0].ts)} cy={clampY(seg[0].ms)} r={1.8} fill={style.color} />
                  }
                  const hasSmoke = seg.some((p) => p.maxMs - p.minMs >= 0.5)
                  const linePts = seg.map((p) => `${geom.x(p.ts).toFixed(1)},${clampY(p.ms).toFixed(1)}`).join(' ')
                  // Clamp outer smoke envelope to non-outlier bounds so rare 1s TCP SYN
                  // retransmit spikes do not paint a solid curtain across the plot.
                  const outerSeg = seg.map((p) => ({
                    ...p,
                    maxMs: p.maxMs > geom.maxMs ? p.p75Ms : p.maxMs,
                    minMs: p.minMs < geom.minMs ? p.p25Ms : p.minMs,
                  }))
                  return (
                    <g key={idx}>
                      {hasSmoke ? (
                        <>
                          <path
                            d={buildRibbonPath(outerSeg, geom.x, clampY, 'maxMs', 'minMs')}
                            fill={style.color}
                            fillOpacity={isSingleSeries ? 0.14 : 0.09}
                            className="sh-lat-smoke-outer"
                          />
                          <path
                            d={buildRibbonPath(seg, geom.x, clampY, 'p75Ms', 'p25Ms')}
                            fill={style.color}
                            fillOpacity={isSingleSeries ? 0.24 : 0.16}
                            className="sh-lat-smoke-inner"
                          />
                        </>
                      ) : (
                        <path
                          d={`M${geom.x(seg[0].ts).toFixed(1)},${baselineY.toFixed(1)} L${seg.map((p) => `${geom.x(p.ts).toFixed(1)},${clampY(p.ms).toFixed(1)}`).join(' L')} L${geom.x(seg[seg.length - 1].ts).toFixed(1)},${baselineY.toFixed(1)} Z`}
                          fill={`url(#${gradPrefix}-g-${s.task_id})`}
                        />
                      )}
                      <polyline
                        points={linePts}
                        fill="none"
                        stroke={style.color}
                        strokeWidth={isSingleSeries ? 1.7 : 1.45}
                        strokeLinecap="round"
                        strokeLinejoin="round"
                      />
                    </g>
                  )
                })}

                {/* Dashed red bridges & endpoint dots across full-loss outages */}
                {bridges.map((b, idx) => (
                  <g key={`b-${idx}`}>
                    <line
                      x1={b.x1}
                      y1={b.y1}
                      x2={b.x2}
                      y2={b.y2}
                      className="sh-lat-outage-bridge"
                    />
                    <circle cx={b.x1} cy={b.y1} r={2.6} className="sh-lat-outage-dot" />
                    <circle cx={b.x2} cy={b.y2} r={2.6} className="sh-lat-outage-dot" />
                  </g>
                ))}

                {/* Subtle amber micro-dots on the curve for partial packet loss */}
                {pts.map((p, idx) =>
                  !p.loss && p.lossRate > 0 ? (
                    <circle
                      key={`pl-${idx}`}
                      cx={geom.x(p.ts)}
                      cy={clampY(p.ms)}
                      r={2.1}
                      className="sh-lat-partial-dot"
                    />
                  ) : null,
                )}
              </g>
            )
          })}

          {/* Brush-to-zoom selection */}
          {brush && (
            <rect
              x={Math.min(brush.startX, brush.curX)}
              y={top}
              width={Math.max(2, Math.abs(brush.curX - brush.startX))}
              height={chartH}
              rx={2}
              className="sh-lat-brush"
            />
          )}
        </g>

        {/* Hover crosshair & tooltip */}
        {hoverTime !== null && !brush && hoveredRows.length > 0 && (
          <g className="tr-tooltip" pointerEvents="none">
            <line x1={hoverX} x2={hoverX} y1={top} y2={baselineY} className="tr-crosshair" />
            {hoveredRows.map(({ s, style, pt }) => {
              if (!pt) return null
              if (pt.loss) {
                return (
                  <circle
                    key={s.task_id}
                    cx={geom.x(pt.ts)}
                    cy={baselineY - 6}
                    r={3.5}
                    fill="var(--console-error)"
                    stroke="var(--console-container)"
                    strokeWidth={1.8}
                  />
                )
              }
              return (
                <circle
                  key={s.task_id}
                  cx={geom.x(pt.ts)}
                  cy={Math.max(top, Math.min(baselineY, geom.y(pt.ms)))}
                  r={3.2}
                  fill={style.color}
                  stroke="var(--console-container)"
                  strokeWidth={1.8}
                />
              )
            })}
            <rect x={tooltipX} y={tooltipY} width={tooltipW} height={tooltipH} rx={8} className="tr-tooltip-box" />
            <text x={tooltipX + 10} y={tooltipY + 17} className="tr-tooltip-time">
              {formatTooltipTime(hoverTime, geom.span)}
            </text>
            {hoveredRows.map(({ s, style, pt }, idx) => (
              <g key={s.task_id}>
                <circle
                  cx={tooltipX + 13}
                  cy={tooltipY + 33 + idx * 20}
                  r={3}
                  fill={pt?.loss ? 'var(--console-error)' : style.color}
                />
                <text x={tooltipX + 21} y={tooltipY + 37 + idx * 20} className="tr-tooltip-value">
                  {s.name}：
                  {!pt ? (
                    '—'
                  ) : pt.loss ? (
                    <tspan className="sh-lat-tooltip-loss">断线</tspan>
                  ) : (
                    <>
                      {formatMs(pt.ms)}
                      {pt.maxMs - pt.minMs >= 1 && ` (${Math.round(pt.minMs)}–${Math.round(pt.maxMs)})`}
                      {pt.lossRate > 0 && (
                        <tspan className="sh-lat-tooltip-loss"> · 丢包 {formatLossRate(pt.lossRate)}</tspan>
                      )}
                    </>
                  )}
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
  const [zoomWindow, setZoomWindow] = useState<[number, number] | null>(null)
  const [liveByTask, setLiveByTask] = useState<Record<number, LatencyPoint[]>>({})
  const [liveMaxTs, setLiveMaxTs] = useState<number | null>(null)

  const { data, loading, error, refresh } = useForegroundQuery(useCallback((signal: AbortSignal) =>
    getServerLatency(serverId, range, signal), [serverId, range]), 60000)

  // Clear buffered live deltas whenever fresh HTTP snapshot arrives or range/server changes.
  useEffect(() => {
    setLiveByTask({})
    setLiveMaxTs(null)
  }, [data, serverId, range])

  useEffect(() => {
    setZoomWindow(null)
  }, [serverId, range])

  // Merge incoming agent SSE latency probes immediately so the chart advances
  // in lockstep with each agent report.
  useEffect(() => {
    if (!liveLatency || liveLatency.server_id !== serverId || liveLatency.samples.length === 0) return
    let newestTs = 0
    setLiveByTask((prev) => {
      const next = { ...prev }
      for (const s of liveLatency.samples) {
        const ts = Date.parse(s.time)
        if (!Number.isFinite(ts)) continue
        if (ts > newestTs) newestTs = ts
        const list = next[s.task_id] ? [...next[s.task_id]] : []
        const last = list[list.length - 1]
        if (last && Date.parse(last.time) >= ts) continue
        list.push({
          time: s.time,
          latency_ms: s.loss || s.latency_ms < 0 ? -1 : Math.round(s.latency_ms * 10) / 10,
          loss: s.loss || s.latency_ms < 0,
          loss_rate: s.loss || s.latency_ms < 0 ? 100 : 0,
        })
        if (list.length > 240) list.splice(0, list.length - 240)
        next[s.task_id] = list
      }
      return next
    })
    if (newestTs > 0) {
      setLiveMaxTs((prev) => (prev === null || newestTs > prev ? newestTs : prev))
    }
  }, [liveLatency, serverId])

  const { mergedSeries, windowStartMs, windowEndMs } = useMemo(() => {
    const baseSeries = data?.series ?? []
    const spanMs = rangeDurationMs(range)
    const baseEnd = data?.window_end ? Date.parse(data.window_end) : NaN
    const baseStart = data?.window_start ? Date.parse(data.window_start) : NaN

    let winEnd = Number.isFinite(baseEnd) ? baseEnd : null
    if (liveMaxTs !== null && (winEnd === null || liveMaxTs > winEnd)) {
      winEnd = liveMaxTs
    }
    const winStart = winEnd !== null
      ? (liveMaxTs !== null && Number.isFinite(baseEnd) && liveMaxTs > baseEnd
          ? winEnd - spanMs
          : (Number.isFinite(baseStart) ? baseStart : winEnd - spanMs))
      : (Number.isFinite(baseStart) ? baseStart : null)

    const merged = baseSeries.map((s) => {
      const extra = liveByTask[s.task_id]
      if (!extra || extra.length === 0) return s
      const lastBaseTs = s.points.length > 0 ? Date.parse(s.points[s.points.length - 1].time) : -Infinity
      const appended = extra.filter((p) => Date.parse(p.time) > lastBaseTs)
      if (appended.length === 0) return s

      const cutoff = winStart !== null ? winStart - 60_000 : -Infinity
      const combined = [...s.points, ...appended].filter((p) => Date.parse(p.time) >= cutoff)
      const newest = appended[appended.length - 1]
      return {
        ...s,
        latest_ms: newest.loss ? -1 : newest.latency_ms,
        sample_count: s.sample_count + appended.length,
        points: combined,
      }
    })

    return { mergedSeries: merged, windowStartMs: winStart, windowEndMs: winEnd }
  }, [data, liveByTask, liveMaxTs, range])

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
          {zoomWindow && (
            <button
              type="button"
              className="sh-lat-reset-btn"
              onClick={() => setZoomWindow(null)}
            >
              重置
            </button>
          )}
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

      {error ? (
        <RequestState error={error} loading={false} hasData={false} onRetry={refresh}>{null}</RequestState>
      ) : loading && mergedSeries.length === 0 ? (
        <div className="sh-port-empty">加载中…</div>
      ) : mergedSeries.length === 0 ? (
        <div className="sh-port-empty"><Link className="entity-link" to="/admin/settings">暂未配置延迟监测任务</Link></div>
      ) : (
        <>
          <div className="sh-lat-chips">
            {mergedSeries.map((s, idx) => {
              const style = LINE_PALETTE[idx % LINE_PALETTE.length]
              const hidden = hiddenTaskIds.has(s.task_id)
              const isDown = s.sample_count > 0 && s.latest_ms < 0
              const displayMs = isDown ? -1 : (s.latest_ms >= 0 ? s.latest_ms : s.avg_ms)
              const detailTitle = s.avg_ms > 0
                ? `${s.name} (${s.type.toUpperCase()} · ${s.target})\n最新 ${formatMs(s.latest_ms)} · 均值 ${formatMs(s.avg_ms)} · 最小 ${formatMs(s.min_ms)} · 最大 ${formatMs(s.max_ms)} · 丢包 ${s.loss_rate.toFixed(1)}%`
                : `${s.name} (${s.type.toUpperCase()} · ${s.target})`
              return (
                <button
                  key={s.task_id}
                  type="button"
                  title={detailTitle}
                  aria-pressed={!hidden}
                  className={`sh-lat-chip${hidden ? ' is-hidden' : ''}${isDown ? ' is-down' : ''}`}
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
                  <span className={`sh-lat-val${isDown ? ' is-down' : ''}`}>{formatMs(displayMs)}</span>
                  {s.loss_rate > 0 && <span className="sh-lat-loss">{s.loss_rate.toFixed(1)}%</span>}
                </button>
              )
            })}
          </div>
          <LatencyChart
            series={mergedSeries}
            windowStartMs={windowStartMs}
            windowEndMs={windowEndMs}
            bucketSec={data?.bucket_sec}
            hiddenTaskIds={hiddenTaskIds}
            zoomWindow={zoomWindow}
            onZoomChange={setZoomWindow}
          />
        </>
      )}
    </section>
  )
}
