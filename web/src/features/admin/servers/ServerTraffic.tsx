import { memo, useCallback, useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react'
import { createPortal } from 'react-dom'
import { Link } from 'react-router-dom'
import { ArrowDown, ArrowUp, ArrowUpDown } from 'lucide-react'
import { Section, Stats } from '../../../components/PageShell'
import { RequestState } from '../../../components/RequestState'
import { Segmented } from '../../../components/ui/segmented'
import { SimpleSelect } from '../../../components/ui/simple-select'
import {
  Table,
  TableBody,
  TableCell,
  TableFooter,
  TableHead,
  TableHeader,
  TableRow,
} from '../../../components/ui/table'
import { errMsg, getServerTraffic, isCanceledRequest } from '../../../lib/api'
import type { TrafficPoint, TrafficPortSeries, TrafficRange, TrafficSeries } from '../../../lib/types'
import { formatBytes } from '../../../lib/util'
import { formatDateTimeHM, formatDateWeekday, formatMonthDay, formatTimeHM, formatTimeHMS } from '../../../lib/time'
import { useForegroundInterval } from '../../../hooks/useForegroundInterval'
import { useSSE } from '../../../hooks/useSSE'
import type { SSEMessage } from '../../../hooks/useSSE'
import { clientXToViewBoxX, useSvgChartSize } from './svgChart'
import '../../../styles/traffic-logs.css'

function rate(n: number): string {
  return `${formatBytes(n)}/s`
}

const SUB_DAY_RANGES: TrafficRange[] = ['15m', '30m', '1h', '6h', '12h', '24h']

function isDailyRange(range: TrafficRange): boolean {
  return !SUB_DAY_RANGES.includes(range)
}

function pointLabel(time: string, range: TrafficRange, timezone?: string): string {
  if (range === '15m') {
    return formatTimeHMS(time)
  }
  if (!isDailyRange(range)) {
    return formatTimeHM(time)
  }
  return formatMonthDay(time, timezone)
}

// Axis labels use at most one decimal so they fit the left gutter.
function axisBytes(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return '0 B'
  if (n < 1024) return `${Math.round(n)} B`
  const units = ['KB', 'MB', 'GB', 'TB', 'PB']
  let value = n / 1024
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit += 1
  }
  return `${value < 10 ? value.toFixed(1) : Math.round(value)} ${units[unit]}`
}

import { formatProtocolLabel } from '../../../lib/protocols'

const TRAFFIC_SERIES = [
  { key: 'download' as const, className: 'tr-line-download', legendClass: 'tr-legend-download', label: '下载' },
  { key: 'upload' as const, className: 'tr-line-upload', legendClass: 'tr-legend-upload', label: '上传' },
]

// Neutral protocol pill (design A has no coloured tags).
export function ProtocolTag({ type }: { type: string }) {
  return <span className="ui-tag">{formatProtocolLabel(type) || type}</span>
}

function TrafficLegend({ showAverage = false, averageLabel = '均值' }: { showAverage?: boolean; averageLabel?: string }) {
  return (
    <div className="tr-legend">
      {TRAFFIC_SERIES.map((item) => <span key={item.key}><i className={item.legendClass} />{item.label}</span>)}
      {showAverage && <span><i className="tr-legend-ma" />{averageLabel}</span>}
    </div>
  )
}

type TrafficChartMode = 'rate' | 'usage'

function chartLabelCount(range: TrafficRange, width: number): number {
  if (width < 420) return range === '15m' ? 3 : 4
  const compact = width < 560
  if (range === '15m') return compact ? 5 : 9
  if (range === '24h') return compact ? 6 : 12
  if (range === '7d') return compact ? 4 : 7
  return compact ? 5 : 10
}

function tooltipTime(time: string, range: TrafficRange, timezone?: string): string {
  if (range === '15m') {
    return formatTimeHMS(time)
  }
  if (isDailyRange(range)) {
    return formatDateWeekday(time, timezone)
  }
  return formatDateTimeHM(time)
}

// TrafficTrend renders one SVG area chart. Memoized: geometry, axes and path
// data are recomputed only when points/width/step/range change; mouse hover
// only re-renders the tooltip overlay.
export const TrafficTrend = memo(function TrafficTrend({
  points,
  range,
  stepSeconds,
  mode,
  timezone,
  height: heightProp = 250,
}: {
  points: TrafficPoint[]
  range: TrafficRange
  stepSeconds: number
  mode: TrafficChartMode
  timezone?: string
  height?: number
}) {
  const containerRef = useRef<HTMLDivElement>(null)
  const svgRef = useRef<SVGSVGElement>(null)
  const { width, height } = useSvgChartSize(svgRef, containerRef, heightProp)
  const [hoveredIndex, setHoveredIndex] = useState<number | null>(null)

  const left = width < 260 ? 44 : 56
  const right = width < 260 ? 18 : 26
  const top = 18
  const bottom = 34
  const chartWidth = Math.max(1, width - left - right)
  const chartHeight = Math.max(1, height - top - bottom)

  const isUsage = mode === 'usage'
  const maLabel = isDailyRange(range) ? '7 日均值' : '滑动均值'

  const chart = useMemo(() => {
    const valueFor = (point: TrafficPoint, key: 'upload' | 'download') => {
      if (isUsage) return point[key]
      const sampledRate = key === 'upload' ? point.upload_rate : point.download_rate
      return sampledRate > 0 ? sampledRate : point[key] / Math.max(1, stepSeconds)
    }
    const totals = points.map((p) => p.upload + p.download)
    const movingAvg = totals.map((_, idx) => {
      const startIdx = Math.max(0, idx - 6)
      let sum = 0
      for (let i = startIdx; i <= idx; i += 1) sum += totals[i]
      return sum / (idx - startIdx + 1)
    })
    const max = isUsage
      ? Math.max(1, ...totals)
      : Math.max(1, ...points.flatMap((p) => [valueFor(p, 'upload'), valueFor(p, 'download')]))
    const slotWidth = points.length > 0 ? chartWidth / points.length : chartWidth
    const barWidth = Math.max(3, Math.min(26, slotWidth * 0.68))
    const x = (index: number) => {
      if (isUsage) {
        return points.length <= 1 ? left + chartWidth / 2 : left + slotWidth * (index + 0.5)
      }
      return left + (points.length <= 1 ? chartWidth / 2 : (index / (points.length - 1)) * chartWidth)
    }
    const y = (value: number) => top + chartHeight - (value / max) * chartHeight
    const line = (key: 'upload' | 'download') =>
      points.map((point, index) => `${x(index)},${y(valueFor(point, key))}`).join(' ')
    const maLine = points.map((_, index) => `${x(index)},${y(movingAvg[index])}`).join(' ')
    const labelCount = Math.min(points.length, chartLabelCount(range, width))
    const labelIndices = points.length > 1
      ? Array.from({ length: labelCount }, (_, i) => Math.round((i / Math.max(1, labelCount - 1)) * (points.length - 1)))
      : [0]
    const labels = points.length
      ? [...new Set(labelIndices)]
          .filter((i) => i < points.length)
          .map((index) => ({ index, text: pointLabel(points[index].time, range, timezone) }))
      : []
    const gridLines = [0, 0.25, 0.5, 0.75, 1].map((ratio) => {
      const gridY = top + chartHeight * ratio
      return { key: ratio, y: gridY, value: max * (1 - ratio) }
    })
    return { valueFor, movingAvg, barWidth, max, x, y, line, maLine, labels, gridLines }
  }, [points, range, stepSeconds, isUsage, timezone, width, left, top, chartWidth, chartHeight])

  const activeIndex = hoveredIndex === null || points.length === 0 ? null : Math.min(hoveredIndex, points.length - 1)
  const activePoint = activeIndex === null ? null : points[activeIndex]

  const choosePoint = useCallback((clientX: number) => {
    const rect = svgRef.current?.getBoundingClientRect()
    if (!rect || rect.width <= 0 || points.length === 0) return
    const plotX = clientXToViewBoxX(clientX, rect, width, height)
    if (isUsage) {
      const raw = Math.floor(((plotX - left) / chartWidth) * points.length)
      setHoveredIndex(Math.max(0, Math.min(points.length - 1, raw)))
      return
    }
    const raw = ((plotX - left) / chartWidth) * (points.length - 1)
    setHoveredIndex(Math.max(0, Math.min(points.length - 1, Math.round(raw))))
  }, [points.length, width, height, left, chartWidth, isUsage])

  const tooltipWidth = Math.min(188, Math.max(112, width - 8))
  const tooltipHeight = isUsage ? 102 : 80
  const tooltipX = activeIndex === null
    ? 0
    : Math.max(4, Math.min(Math.max(4, width - tooltipWidth - 4), chart.x(activeIndex) + (isUsage ? 12 : -tooltipWidth / 2)))
  const tooltipY = top + 8
  const valueLabel = (point: TrafficPoint, key: 'upload' | 'download') =>
    `${formatBytes(chart.valueFor(point, key))}${mode === 'rate' ? '/s' : ''}`
  const baseline = top + chartHeight

  return (
    <div className="tr-chart" ref={containerRef}>
      <svg
        ref={svgRef}
        viewBox={`0 0 ${width} ${height}`}
        role="img"
        aria-label={mode === 'rate' ? '上传下载实时速度趋势图' : '上传下载历史流量柱状图'}
        onMouseMove={(event) => choosePoint(event.clientX)}
        onMouseLeave={() => setHoveredIndex(null)}
        onTouchStart={(event) => {
          const touch = event.touches[0]
          if (touch) choosePoint(touch.clientX)
        }}
        onTouchMove={(event) => {
          const touch = event.touches[0]
          if (touch) choosePoint(touch.clientX)
        }}
        onTouchEnd={() => setHoveredIndex(null)}
        onTouchCancel={() => setHoveredIndex(null)}
      >
        {chart.gridLines.map(({ key, y: gridY, value }) => (
          <g key={key}>
            <line x1={left} x2={width - right} y1={gridY} y2={gridY} className="tr-grid-line" />
            <text x={left - 8} y={gridY + 4} textAnchor="end" className="tr-axis-label">{axisBytes(value)}</text>
          </g>
        ))}

        {isUsage ? (
          <>
            {points.map((point, index) => {
              const cx = chart.x(index)
              const bx = cx - chart.barWidth / 2
              const total = point.download + point.upload
              const downY = chart.y(point.download)
              const downH = Math.max(0, baseline - downY)
              const totalY = chart.y(total)
              const upH = Math.max(0, downY - totalY)
              const dimmed = activeIndex !== null && activeIndex !== index
              const dimClass = dimmed ? ' tr-bar-dim' : ''
              return (
                <g key={point.time || index}>
                  {downH > 0 && (
                    <rect
                      x={bx}
                      y={downY}
                      width={chart.barWidth}
                      height={downH}
                      rx={upH > 0 ? 0 : 2}
                      className={`tr-bar-download${dimClass}`}
                    />
                  )}
                  {upH > 0 && (
                    <rect
                      x={bx}
                      y={totalY}
                      width={chart.barWidth}
                      height={upH}
                      rx={2}
                      className={`tr-bar-upload${dimClass}`}
                    />
                  )}
                </g>
              )
            })}
            {points.length > 1 && (
              <polyline points={chart.maLine} className="tr-ma-line" />
            )}
          </>
        ) : (
          <>
            {points.length > 1 && (
              <polygon
                points={`${chart.x(0)},${baseline} ${chart.line('download')} ${chart.x(points.length - 1)},${baseline}`}
                className="tr-area"
              />
            )}
            {points.length > 0 && TRAFFIC_SERIES.map((item) => (
              <polyline key={item.key} points={chart.line(item.key)} className={`tr-line ${item.className}`} />
            ))}
          </>
        )}

        {chart.labels.map(({ index, text }) => (
          <text key={index} x={chart.x(index)} y={height - 10} textAnchor="middle" className="tr-axis-label">{text}</text>
        ))}

        {activeIndex !== null && activePoint && (
          <g className="tr-tooltip" pointerEvents="none">
            <line x1={chart.x(activeIndex)} x2={chart.x(activeIndex)} y1={top} y2={baseline} className="tr-crosshair" />
            {isUsage ? (
              <circle cx={chart.x(activeIndex)} cy={chart.y(chart.movingAvg[activeIndex])} r="4.5" className="tr-ma-point" />
            ) : (
              <>
                <circle cx={chart.x(activeIndex)} cy={chart.y(chart.valueFor(activePoint, TRAFFIC_SERIES[0].key))} r="4" className={`tr-point ${TRAFFIC_SERIES[0].className}`} />
                <circle cx={chart.x(activeIndex)} cy={chart.y(chart.valueFor(activePoint, TRAFFIC_SERIES[1].key))} r="4" className={`tr-point ${TRAFFIC_SERIES[1].className}`} />
              </>
            )}
            <rect x={tooltipX} y={tooltipY} width={tooltipWidth} height={tooltipHeight} rx="8" className="tr-tooltip-box" />
            <text x={tooltipX + 12} y={tooltipY + 20} className="tr-tooltip-time">{tooltipTime(activePoint.time, range, timezone)}</text>
            {isUsage ? (
              <>
                <text x={tooltipX + 12} y={tooltipY + 44} className="tr-tooltip-value">{maLabel}：{formatBytes(chart.movingAvg[activeIndex])}</text>
                <text x={tooltipX + 12} y={tooltipY + 66} className="tr-tooltip-value">下载：{formatBytes(activePoint.download)}</text>
                <text x={tooltipX + 12} y={tooltipY + 88} className="tr-tooltip-value">上传：{formatBytes(activePoint.upload)}</text>
              </>
            ) : (
              <>
                <text x={tooltipX + 12} y={tooltipY + 43} className="tr-tooltip-value">{TRAFFIC_SERIES[0].label}　{valueLabel(activePoint, TRAFFIC_SERIES[0].key)}</text>
                <text x={tooltipX + 12} y={tooltipY + 64} className="tr-tooltip-value">{TRAFFIC_SERIES[1].label}　{valueLabel(activePoint, TRAFFIC_SERIES[1].key)}</text>
              </>
            )}
          </g>
        )}
      </svg>
    </div>
  )
})

type LiveRate = { upload: number; download: number; connected: boolean }

// Tiny external store so the headline rate cell can follow LiveChart's SSE
// samples without re-rendering the history chart or the port table.
function createLiveRateStore() {
  let value: LiveRate = { upload: 0, download: 0, connected: false }
  const listeners = new Set<() => void>()
  return {
    get: () => value,
    set: (next: LiveRate) => {
      if (next.upload === value.upload && next.download === value.download && next.connected === value.connected) return
      value = next
      listeners.forEach((listener) => listener())
    },
    subscribe: (listener: () => void) => {
      listeners.add(listener)
      return () => { listeners.delete(listener) }
    },
  }
}
type LiveRateStore = ReturnType<typeof createLiveRateStore>

function LiveRateValue({ store, part }: { store: LiveRateStore; part: 'download' | 'upload' }) {
  const live = useSyncExternalStore(store.subscribe, store.get, store.get)
  if (part === 'upload') return <>{live.connected ? `↑ ${rate(live.upload)}` : '连接中…'}</>
  return <>↓ {rate(live.download)}</>
}

// LiveChart owns its own SSE subscription and rolling window so a 3s traffic
// sample only re-renders this panel, never the historical chart or port table.
type StatusHandler = (message: SSEMessage) => void

const LiveChart = memo(function LiveChart({ serverId, rateStore, onStatus }: {
  serverId: number
  rateStore: LiveRateStore
  onStatus?: StatusHandler
}) {
  const [livePoints, setLivePoints] = useState<TrafficPoint[]>([])
  const [sample, setSample] = useState<{ point: TrafficPoint; sampledAt: number } | null>(null)
  const [clock, setClock] = useState(() => performance.now())
  const liveUrl = useMemo(() => `/api/admin/servers/${serverId}/traffic/live`, [serverId])

  const onSSEMessage = useCallback((msg: SSEMessage) => {
    if (msg.kind !== 'traffic') {
      onStatus?.(msg)
      return
    }
    if (!Number.isFinite(msg.ts)) return
    const date = new Date(msg.ts)
    if (Number.isNaN(date.getTime())) return
    const snap = msg.data as { upload_rate?: unknown; download_rate?: unknown } | null
    const rate = (value: unknown) => typeof value === 'number' && Number.isFinite(value) && value >= 0 ? value : 0
    const age = typeof msg.age_ms === 'number' && Number.isFinite(msg.age_ms) && msg.age_ms >= 0 ? msg.age_ms : 0
    const point: TrafficPoint = {
      time: date.toISOString(),
      upload: 0, download: 0,
      upload_rate: rate(snap?.upload_rate),
      download_rate: rate(snap?.download_rate),
      tcp_connections: 0, udp_connections: 0,
    }
    // The panel's age includes backlog/queue time. Local elapsed time uses a
    // monotonic clock, independent of the browser's wall clock or timezone.
    setSample({ point, sampledAt: performance.now() - age })
    setLivePoints((prev) => {
      const next = prev.length >= 100 ? prev.slice(prev.length - 99) : prev.slice()
      next.push(point)
      return next
    })
  }, [onStatus])

  const { connected } = useSSE(liveUrl, true, onSSEMessage)

  const tickClock = useCallback(() => setClock(performance.now()), [])
  useForegroundInterval(tickClock, 3000)

  useEffect(() => {
    // SSE heartbeats only prove the browser can reach the panel. Old backlog
    // or a stalled Agent must not keep a nonzero current speed alive.
    const elapsed = sample ? Math.max(0, Math.max(clock, performance.now()) - sample.sampledAt) : 0
    const fresh = connected && sample && elapsed < 15_000
    rateStore.set({ upload: fresh ? sample.point.upload_rate : 0, download: fresh ? sample.point.download_rate : 0, connected })
    if (sample && !fresh) {
      setLivePoints((points) => {
        const last = points[points.length - 1]
        if (!last || (last.upload_rate === 0 && last.download_rate === 0)) return points
        const zeroTime = new Date(Date.parse(sample.point.time) + elapsed)
        return [...points.slice(-99), {
          // Keep synthetic points in the server's UTC coordinate system, and
          // do not replace the real sample's freshness baseline with them.
          time: Number.isNaN(zeroTime.getTime()) ? sample.point.time : zeroTime.toISOString(),
          upload: 0, download: 0, upload_rate: 0, download_rate: 0,
          tcp_connections: 0, udp_connections: 0,
        }]
      })
    }
  }, [clock, connected, sample, rateStore])

  return (
    <section className="ui-card tr-panel">
      <header className="tr-panel-head">
        <h3>实时速度</h3>
        <TrafficLegend />
      </header>
      <TrafficTrend points={livePoints} range="15m" stepSeconds={3} mode="rate" />
    </section>
  )
})

const RANGE_OPTIONS: { label: string; value: TrafficRange }[] = [
  { label: '1小时', value: '1h' },
  { label: '12小时', value: '12h' },
  { label: '1天', value: '24h' },
  { label: '7天', value: '7d' },
  { label: '30天', value: '30d' },
]

type PortRow = Pick<TrafficPortSeries, 'inbound_id' | 'port' | 'type' | 'upload' | 'download'> & {
  key: string
  label: string
  title: string
}
type SortKey = 'port' | 'download' | 'upload' | 'total'

function useIsCompact() {
  const [compact, setCompact] = useState(() => (typeof window !== 'undefined' ? window.innerWidth < 768 : false))
  useEffect(() => {
    const update = () => setCompact(window.innerWidth < 768)
    window.addEventListener('resize', update)
    return () => window.removeEventListener('resize', update)
  }, [])
  return compact
}

const bytesSorter = <T extends { upload: number; download: number }>(key: 'upload' | 'download' | 'total') =>
  (a: T, b: T) => (key === 'total' ? a.upload + a.download - (b.upload + b.download) : a[key] - b[key])

// ServerTraffic renders the traffic page for one node: headline totals, live
// rate, history and the per-inbound breakdown. titleExtra (the host selector)
// sits in the page header next to the range control.
export default function ServerTraffic({ serverId, toolbar, onStatus }: { serverId: number; toolbar?: HTMLElement | null; onStatus?: StatusHandler }) {
  const compact = useIsCompact()
  const [data, setData] = useState<TrafficSeries | null>(null)
  const [loading, setLoading] = useState(false)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [range, setRange] = useState<TrafficRange>('24h')
  const [sortKey, setSortKey] = useState<SortKey>('total')
  const [sortDir, setSortDir] = useState<'asc' | 'desc'>('desc')
  const loadAbortRef = useRef<AbortController | null>(null)
  const loadGenerationRef = useRef(0)
  const rateStore = useMemo(() => createLiveRateStore(), [])

  const toggleSort = (key: SortKey) => {
    if (sortKey === key) {
      setSortDir((prev) => (prev === 'desc' ? 'asc' : 'desc'))
    } else {
      setSortKey(key)
      setSortDir('desc')
    }
  }

  const load = useCallback(async (quiet = false) => {
    loadAbortRef.current?.abort()
    const controller = new AbortController()
    const generation = ++loadGenerationRef.current
    loadAbortRef.current = controller
    if (!quiet) {
      setLoading(true)
      setLoadError(null)
    }
    try {
      const next = await getServerTraffic(serverId, range, controller.signal)
      if (generation === loadGenerationRef.current) {
        setData(next)
        setLoadError(null)
      }
    } catch (error) {
      if (generation === loadGenerationRef.current && !isCanceledRequest(error)) {
        setLoadError(errMsg(error))
      }
    } finally {
      if (generation === loadGenerationRef.current) {
        loadAbortRef.current = null
        if (!quiet) setLoading(false)
      }
    }
  }, [range, serverId])

  useEffect(() => {
    setData(null)
    setLoadError(null)
    void load()
  }, [load])
  const refreshQuiet = useCallback(() => { void load(true) }, [load])
  useForegroundInterval(refreshQuiet, 60000)

  useEffect(() => () => {
    loadGenerationRef.current += 1
    loadAbortRef.current?.abort()
  }, [])

  const portRows: PortRow[] = useMemo(() => {
    if (!data) return []
    const rows: PortRow[] = []
    for (const p of data.ports) {
      if (p.users && p.users.length > 0) {
        for (const u of p.users) {
          rows.push({
            key: `${p.inbound_id}-u-${u.user_id}`,
            inbound_id: p.inbound_id,
            label: u.email,
            title: `${u.email} · ${p.tag}`,
            port: p.port,
            type: p.type,
            upload: u.upload,
            download: u.download,
          })
        }
      } else {
        rows.push({
          key: `p-${p.inbound_id}`,
          inbound_id: p.inbound_id,
          label: p.tag,
          title: p.tag,
          port: p.port,
          type: p.type,
          upload: p.upload,
          download: p.download,
        })
      }
    }
    const cmp = sortKey === 'port'
      ? (a: PortRow, b: PortRow) => a.port - b.port
      : bytesSorter<PortRow>(sortKey)
    rows.sort((a, b) => (sortDir === 'asc' ? cmp(a, b) : cmp(b, a)))
    return rows
  }, [data, sortKey, sortDir])
  const unattributedUpload = data?.unattributed_upload ?? 0
  const unattributedDownload = data?.unattributed_download ?? 0
  const available = !!data && (!!data.available || !!data.updated_at)
  const total = (value: number) => (available ? formatBytes(value) : '—')

  const sortIcon = (key: SortKey) => {
    if (sortKey !== key) return <ArrowUpDown className="size-3 opacity-40" />
    return sortDir === 'asc' ? <ArrowUp className="size-3" /> : <ArrowDown className="size-3" />
  }

  return (
    <>
      {toolbar && createPortal(
        <div className="tr-actions">
          {compact ? (
            <SimpleSelect
              aria-label="历史统计范围"
              className="w-[138px]"
              options={RANGE_OPTIONS}
              value={range}
              onValueChange={(v) => setRange(v as TrafficRange)}
            />
          ) : (
            <Segmented<TrafficRange> className="tr-range" aria-label="历史统计范围" options={RANGE_OPTIONS} value={range} onChange={setRange} />
          )}
        </div>,
        toolbar,
      )}
      <div className="tr-page">

      <Stats
        items={[
          { label: '下载', value: total(data?.download ?? 0) },
          { label: '上传', value: total(data?.upload ?? 0) },
          { label: '合计', value: total((data?.upload ?? 0) + (data?.download ?? 0)) },
          {
            label: '实时速率',
            value: <LiveRateValue store={rateStore} part="download" />,
            hint: <LiveRateValue store={rateStore} part="upload" />,
          },
        ]}
      />

      <div className="tr-grid">
        <LiveChart key={serverId} serverId={serverId} rateStore={rateStore} onStatus={onStatus} />
        <section className="ui-card tr-panel">
          <header className="tr-panel-head">
            <h3>
              历史用量
              <span className="tr-panel-note mono">UTC</span>
            </h3>
            <TrafficLegend showAverage averageLabel={isDailyRange(range) ? '7 日均值' : '均值'} />
          </header>
          <RequestState
            loading={loading}
            error={loadError}
            hasData={!!data}
            onRetry={() => void load()}
          >
            {data ? (
              <TrafficTrend points={data.points} range={range} stepSeconds={data.step_seconds} mode="usage" timezone={data.timezone} />
            ) : (
              <div className="tr-chart-empty">暂无数据</div>
            )}
          </RequestState>
        </section>
      </div>

      {data && available ? (
        <Section title="入站">
          <div className="overflow-hidden rounded-[var(--app-radius)] border border-[var(--console-border)] bg-[var(--console-container)]">
            <Table className="tr-port-table" style={{ tableLayout: 'fixed', minWidth: compact ? 600 : undefined }}>
              <TableHeader>
                <TableRow className="border-b border-[var(--console-border)] bg-[var(--console-surface)] hover:bg-[var(--console-surface)]">
                  <TableHead style={{ width: compact ? 130 : undefined }} className="h-10 px-4 text-xs font-medium text-[var(--console-muted)]">标签</TableHead>
                  <TableHead style={{ width: compact ? 100 : 130 }} className="h-10 px-4 text-xs font-medium text-[var(--console-muted)]">协议</TableHead>
                  <TableHead style={{ width: compact ? 76 : 100 }} className="h-10 px-4 text-xs font-medium text-[var(--console-muted)]">
                    <button type="button" className="inline-flex items-center gap-1 hover:text-[var(--console-ink)]" onClick={() => toggleSort('port')}>
                      端口{sortIcon('port')}
                    </button>
                  </TableHead>
                  <TableHead style={{ width: compact ? 104 : 140 }} className="h-10 px-4 text-right text-xs font-medium text-[var(--console-muted)]">
                    <button type="button" className="inline-flex items-center justify-end gap-1 hover:text-[var(--console-ink)]" onClick={() => toggleSort('download')}>
                      下载{sortIcon('download')}
                    </button>
                  </TableHead>
                  <TableHead style={{ width: compact ? 104 : 140 }} className="h-10 px-4 text-right text-xs font-medium text-[var(--console-muted)]">
                    <button type="button" className="inline-flex items-center justify-end gap-1 hover:text-[var(--console-ink)]" onClick={() => toggleSort('upload')}>
                      上传{sortIcon('upload')}
                    </button>
                  </TableHead>
                  <TableHead style={{ width: compact ? 110 : 150 }} className="h-10 px-4 text-right text-xs font-medium text-[var(--console-muted)]">
                    <button type="button" className="inline-flex items-center justify-end gap-1 hover:text-[var(--console-ink)]" onClick={() => toggleSort('total')}>
                      合计{sortIcon('total')}
                    </button>
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {portRows.length === 0 ? (
                  <TableRow className="hover:bg-transparent">
                    <TableCell colSpan={6} className="h-20 text-center text-[13px] text-[var(--console-faint)]">
                      暂无入站
                    </TableCell>
                  </TableRow>
                ) : portRows.map((row) => (
                  <TableRow key={row.key} className="border-b border-[var(--console-border)] last:border-0 hover:bg-[var(--console-surface)]/70">
                    <TableCell className="truncate px-4 py-3" title={row.title}>
                      <Link className="tr-tag-name entity-link" to={`/admin/servers/${serverId}/inbounds`}>{row.label}</Link>
                    </TableCell>
                    <TableCell className="px-4 py-3"><ProtocolTag type={row.type} /></TableCell>
                    <TableCell className="px-4 py-3"><span className="mono">{row.port}</span></TableCell>
                    <TableCell className="px-4 py-3 text-right"><span className="mono">{formatBytes(row.download)}</span></TableCell>
                    <TableCell className="px-4 py-3 text-right"><span className="mono muted">{formatBytes(row.upload)}</span></TableCell>
                    <TableCell className="px-4 py-3 text-right"><span className="mono tr-strong">{formatBytes(row.upload + row.download)}</span></TableCell>
                  </TableRow>
                ))}
              </TableBody>
              {unattributedUpload + unattributedDownload > 0 && (
                <TableFooter className="border-t border-[var(--console-border)] bg-[var(--console-surface)]/50 font-normal">
                  <TableRow className="tr-summary-row hover:bg-transparent">
                    <TableCell className="px-4 py-3"><span className="muted">未归属</span></TableCell>
                    <TableCell className="px-4 py-3"><span className="faint">—</span></TableCell>
                    <TableCell className="px-4 py-3"><span className="faint">—</span></TableCell>
                    <TableCell className="px-4 py-3 text-right"><span className="mono">{formatBytes(unattributedDownload)}</span></TableCell>
                    <TableCell className="px-4 py-3 text-right"><span className="mono muted">{formatBytes(unattributedUpload)}</span></TableCell>
                    <TableCell className="px-4 py-3 text-right"><span className="mono tr-strong">{formatBytes(unattributedUpload + unattributedDownload)}</span></TableCell>
                  </TableRow>
                </TableFooter>
              )}
            </Table>
          </div>
        </Section>
      ) : data && !data.available ? (
        <div className="ui-card ui-empty tr-unavailable">
          <strong>暂未采集到流量</strong>
          <span>重连 Agent 或重新下发配置后开始统计</span>
        </div>
      ) : null}
      </div>
    </>
  )
}
