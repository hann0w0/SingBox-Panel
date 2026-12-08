import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Pencil, Plus, Settings2, Trash2 } from 'lucide-react'
import { Button, Form, Input, Modal, Popconfirm, Select, Switch, message } from '../../../components/kit'
import { MODAL_MD } from '../../../components/kit/modal'
import {
  createLatencyTask,
  deleteLatencyTask,
  errMsg,
  getServerLatency,
  isCanceledRequest,
  listLatencyTasks,
  listServers,
  updateLatencyTask,
} from '../../../lib/api'
import type {
  LatencyProbeType,
  LatencySeries,
  LatencyTask,
  Server,
  TrafficRange,
} from '../../../lib/types'

const LINE_PALETTE = [
  { color: 'var(--console-ink)', dash: undefined },
  { color: 'color-mix(in srgb, var(--console-ink) 55%, transparent)', dash: undefined },
  { color: 'color-mix(in srgb, var(--console-ink) 32%, transparent)', dash: undefined },
  { color: 'var(--console-ink)', dash: '4 3' },
  { color: 'color-mix(in srgb, var(--console-ink) 55%, transparent)', dash: '4 3' },
]

const TYPE_OPTIONS: { value: LatencyProbeType; label: string }[] = [
  { value: 'tcp', label: 'TCP' },
  { value: 'icmp', label: 'ICMP' },
  { value: 'http', label: 'HTTP' },
]

const LATENCY_RANGE_OPTIONS: { value: TrafficRange; label: string }[] = [
  { value: '1h', label: '1小时' },
  { value: '6h', label: '6小时' },
  { value: '24h', label: '1天' },
  { value: '7d', label: '7天' },
  { value: '30d', label: '30天' },
]

function formatMs(ms: number): string {
  if (!Number.isFinite(ms) || ms < 0) return '超时'
  return `${ms < 10 ? ms.toFixed(1) : Math.round(ms)} ms`
}

function formatAxisTime(ts: number, range: TrafficRange): string {
  const d = new Date(ts)
  if (Number.isNaN(d.getTime())) return ''
  if (range === '7d' || range === '30d') {
    return d.toLocaleDateString('zh-CN', { timeZone: 'UTC', month: '2-digit', day: '2-digit' })
  }
  return d.toLocaleTimeString('zh-CN', { timeZone: 'UTC', hour: '2-digit', minute: '2-digit' })
}

function formatTooltipTime(ts: number, range: TrafficRange): string {
  const d = new Date(ts)
  if (Number.isNaN(d.getTime())) return ''
  if (range === '7d' || range === '30d') {
    return d.toLocaleString('zh-CN', { timeZone: 'UTC', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
  }
  return d.toLocaleTimeString('zh-CN', { timeZone: 'UTC', hour: '2-digit', minute: '2-digit', second: '2-digit' })
}

function LatencyChart({
  series,
  range,
  focusedTaskId,
}: {
  series: LatencySeries[]
  range: TrafficRange
  focusedTaskId: number | null
}) {
  const containerRef = useRef<HTMLDivElement>(null)
  const svgRef = useRef<SVGSVGElement>(null)
  const [width, setWidth] = useState(1)
  const [hoverTime, setHoverTime] = useState<number | null>(null)

  useEffect(() => {
    const el = containerRef.current
    if (!el) return
    const measure = () => setWidth(Math.max(1, Math.floor(el.getBoundingClientRect().width || el.clientWidth)))
    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(el)
    return () => observer.disconnect()
  }, [])

  const visibleSeries = useMemo(
    () => (focusedTaskId === null ? series : series.filter((s) => s.task_id === focusedTaskId)),
    [series, focusedTaskId],
  )

  const height = 210
  const left = 46
  const right = 14
  const top = 14
  const bottom = 28
  const chartW = Math.max(1, width - left - right)
  const chartH = height - top - bottom

  const geom = useMemo(() => {
    let minT = Infinity
    let maxT = -Infinity
    let maxMs = 10
    const parsed = visibleSeries.map((s, idx) => {
      const pts = s.points
        .map((p) => ({ ts: Date.parse(p.time), ms: p.latency_ms, loss: p.loss || p.latency_ms < 0 }))
        .filter((p) => Number.isFinite(p.ts))
      for (const p of pts) {
        if (p.ts < minT) minT = p.ts
        if (p.ts > maxT) maxT = p.ts
        if (!p.loss && p.ms > maxMs) maxMs = p.ms
      }
      const origIdx = series.findIndex((item) => item.task_id === s.task_id)
      const style = LINE_PALETTE[(origIdx >= 0 ? origIdx : idx) % LINE_PALETTE.length]
      return { series: s, pts, style }
    })
    if (!Number.isFinite(minT) || !Number.isFinite(maxT)) {
      return { parsed, minT: 0, maxT: 1, maxMs: 10, x: () => left, y: () => top + chartH, gridLines: [], xLabels: [] }
    }
    if (maxT === minT) maxT = minT + 60_000
    maxMs = Math.ceil(maxMs * 1.15)
    const x = (ts: number) => left + ((ts - minT) / (maxT - minT)) * chartW
    const y = (ms: number) => top + chartH - (ms / maxMs) * chartH
    const gridLines = [0, 0.33, 0.66, 1].map((r) => ({
      key: r,
      y: top + chartH * r,
      label: `${Math.round(maxMs * (1 - r))} ms`,
    }))
    const xCount = width < 380 ? 3 : 5
    const xLabels = Array.from({ length: xCount }, (_, i) => {
      const ratio = i / Math.max(1, xCount - 1)
      const ts = minT + (maxT - minT) * ratio
      return { key: i, x: left + chartW * ratio, text: formatAxisTime(ts, range) }
    })
    return { parsed, minT, maxT, maxMs, x, y, gridLines, xLabels }
  }, [visibleSeries, series, width, chartW, chartH, left, top, range])

  const hasAnyPoints = geom.parsed.some((p) => p.pts.length > 0)

  const handleMove = useCallback((clientX: number) => {
    const rect = svgRef.current?.getBoundingClientRect()
    if (!rect || rect.width <= 0 || !hasAnyPoints) return
    const plotX = ((clientX - rect.left) / rect.width) * width
    const ratio = Math.max(0, Math.min(1, (plotX - left) / chartW))
    setHoverTime(geom.minT + (geom.maxT - geom.minT) * ratio)
  }, [hasAnyPoints, width, left, chartW, geom.minT, geom.maxT])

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

  if (!hasAnyPoints) {
    return <div className="sh-port-empty">暂无延迟采样数据</div>
  }

  const hoverX = hoverTime !== null ? geom.x(hoverTime) : 0
  const tooltipW = Math.min(184, Math.max(120, width - 12))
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
        onTouchMove={(e) => {
          const touch = e.touches[0]
          if (touch) handleMove(touch.clientX)
        }}
      >
        {geom.gridLines.map((g) => (
          <g key={g.key}>
            <line x1={left} x2={width - right} y1={g.y} y2={g.y} className="tr-grid-line" />
            <text x={left - 6} y={g.y + 4} textAnchor="end" className="tr-axis-label">{g.label}</text>
          </g>
        ))}

        {geom.parsed.map(({ series: s, pts, style }) => {
          // Split into contiguous non-loss segments so packet loss creates visible gaps.
          const segments: string[] = []
          let current: string[] = []
          for (const p of pts) {
            if (p.loss) {
              if (current.length > 0) {
                segments.push(current.join(' '))
                current = []
              }
            } else {
              current.push(`${geom.x(p.ts)},${geom.y(p.ms)}`)
            }
          }
          if (current.length > 0) segments.push(current.join(' '))
          return (
            <g key={s.task_id}>
              {segments.map((seg, idx) => (
                <polyline
                  key={idx}
                  points={seg}
                  fill="none"
                  stroke={style.color}
                  strokeWidth={1.6}
                  strokeDasharray={style.dash}
                  strokeLinecap="round"
                  strokeLinejoin="round"
                />
              ))}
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
            {hoveredRows.map(({ s, pt }, idx) => (
              <text key={s.task_id} x={tooltipX + 10} y={tooltipY + 37 + idx * 20} className="tr-tooltip-value">
                {s.name}：{pt ? formatMs(pt.loss ? -1 : pt.ms) : '—'}
              </text>
            ))}
          </g>
        )}
      </svg>
    </div>
  )
}

export default function LatencyCard({
  serverId,
}: {
  serverId: number
}) {
  const [range, setRange] = useState<TrafficRange>('24h')
  const [series, setSeries] = useState<LatencySeries[]>([])
  const [loading, setLoading] = useState(true)
  const [focusedTaskId, setFocusedTaskId] = useState<number | null>(null)

  const [manageOpen, setManageOpen] = useState(false)
  const [tasks, setTasks] = useState<LatencyTask[]>([])
  const [servers, setServers] = useState<Server[]>([])
  const [editing, setEditing] = useState<LatencyTask | null>(null)
  const [formOpen, setFormOpen] = useState(false)
  const [saving, setSaving] = useState(false)

  const [name, setName] = useState('')
  const [probeType, setProbeType] = useState<LatencyProbeType>('tcp')
  const [target, setTarget] = useState('')
  const [intervalSec, setIntervalSec] = useState('60')
  const [allServers, setAllServers] = useState(true)
  const [serverIDs, setServerIDs] = useState<number[]>([])
  const [enabled, setEnabled] = useState(true)

  const loadSeries = useCallback(async (signal?: AbortSignal) => {
    try {
      const res = await getServerLatency(serverId, range, signal)
      if (signal?.aborted) return
      setSeries(res.series || [])
    } catch (err) {
      if (isCanceledRequest(err)) return
    } finally {
      if (!signal?.aborted) setLoading(false)
    }
  }, [serverId, range])

  useEffect(() => {
    setLoading(true)
    const controller = new AbortController()
    void loadSeries(controller.signal)
    const timer = window.setInterval(() => void loadSeries(), 30000)
    return () => {
      controller.abort()
      window.clearInterval(timer)
    }
  }, [loadSeries])

  const loadManageData = useCallback(async () => {
    try {
      const [taskList, serverList] = await Promise.all([listLatencyTasks(), listServers()])
      setTasks(taskList)
      setServers(serverList)
    } catch (err) {
      message.error(errMsg(err))
    }
  }, [])

  const openManage = () => {
    setManageOpen(true)
    setFormOpen(false)
    setEditing(null)
    void loadManageData()
  }

  const openCreate = () => {
    setEditing(null)
    setName('')
    setProbeType('tcp')
    setTarget('')
    setIntervalSec('60')
    setAllServers(true)
    setServerIDs([])
    setEnabled(true)
    setFormOpen(true)
  }

  const openEdit = (t: LatencyTask) => {
    setEditing(t)
    setName(t.name)
    setProbeType(t.type)
    setTarget(t.target)
    setIntervalSec(String(t.interval_sec || 60))
    setAllServers(t.all_servers)
    setServerIDs(t.server_ids || [])
    setEnabled(t.enabled)
    setFormOpen(true)
  }

  const onSubmitTask = async () => {
    const trimmedName = name.trim()
    const trimmedTarget = target.trim()
    const interval = Number(intervalSec)
    if (!trimmedName) {
      message.error('请输入任务名称')
      return
    }
    if (!trimmedTarget) {
      message.error('请输入监测目标')
      return
    }
    if (!Number.isFinite(interval) || interval < 10 || interval > 3600) {
      message.error('探测间隔需在 10 到 3600 秒之间')
      return
    }
    setSaving(true)
    try {
      const payload = {
        name: trimmedName,
        type: probeType,
        target: trimmedTarget,
        interval_sec: Math.round(interval),
        all_servers: allServers,
        server_ids: allServers ? [] : serverIDs,
        enabled,
      }
      if (editing) {
        await updateLatencyTask(editing.id, payload)
        message.success('监测任务已更新')
      } else {
        await createLatencyTask(payload)
        message.success('监测任务已创建')
      }
      setFormOpen(false)
      setEditing(null)
      await loadManageData()
      void loadSeries()
    } catch (err) {
      message.error(errMsg(err))
    } finally {
      setSaving(false)
    }
  }

  const onDeleteTask = async (id: number) => {
    try {
      await deleteLatencyTask(id)
      message.success('已删除监测任务')
      await loadManageData()
      void loadSeries()
    } catch (err) {
      message.error(errMsg(err))
    }
  }

  const onToggleTask = async (t: LatencyTask, checked: boolean) => {
    try {
      await updateLatencyTask(t.id, {
        name: t.name,
        type: t.type,
        target: t.target,
        interval_sec: t.interval_sec,
        all_servers: t.all_servers,
        server_ids: t.server_ids,
        enabled: checked,
      })
      await loadManageData()
      void loadSeries()
    } catch (err) {
      message.error(errMsg(err))
    }
  }

  return (
    <section className="sh-card" aria-label="延迟监测">
      <div className="sh-card-head">
        <h3>延迟监测</h3>
        <div className="sh-card-head-ops">
          <Select
            size="small"
            className="sh-inline-range"
            aria-label="延迟监测时间范围"
            popupMatchSelectWidth={false}
            value={range}
            onChange={(v) => setRange(v as TrafficRange)}
            options={LATENCY_RANGE_OPTIONS}
          />
          <Button size="small" icon={<Settings2 size={13} />} onClick={openManage}>
            任务管理
          </Button>
        </div>
      </div>

      {loading && series.length === 0 ? (
        <div className="sh-port-empty">加载中…</div>
      ) : series.length === 0 ? (
        <div className="sh-port-empty">暂未配置延迟监测任务</div>
      ) : (
        <>
          <div className="sh-lat-chips">
            {series.map((s, idx) => {
              const style = LINE_PALETTE[idx % LINE_PALETTE.length]
              const active = focusedTaskId === s.task_id
              return (
                <button
                  key={s.task_id}
                  type="button"
                  className={`sh-lat-chip${active ? ' is-active' : ''}`}
                  onClick={() => setFocusedTaskId(active ? null : s.task_id)}
                >
                  <span className="sh-lat-chip-top">
                    <i className="sh-lat-dot" style={{ background: style.color }} />
                    <span className="sh-lat-name">{s.name}</span>
                    <span className="sh-lat-proto">{s.type.toUpperCase()}</span>
                  </span>
                  <span className="sh-lat-chip-val">
                    <strong>{formatMs(s.latest_ms)}</strong>
                    {s.loss_rate > 0 && <span className="sh-lat-loss">丢包 {s.loss_rate.toFixed(1)}%</span>}
                  </span>
                </button>
              )
            })}
          </div>
          <LatencyChart series={series} range={range} focusedTaskId={focusedTaskId} />
        </>
      )}

      <Modal
        open={manageOpen}
        title={formOpen ? (editing ? '编辑延迟监测任务' : '新增延迟监测任务') : '延迟监测任务'}
        width={MODAL_MD}
        onCancel={() => {
          if (formOpen) {
            setFormOpen(false)
            setEditing(null)
          } else {
            setManageOpen(false)
          }
        }}
        footer={
          formOpen
            ? [
                <Button key="back" disabled={saving} onClick={() => { setFormOpen(false); setEditing(null) }}>
                  返回
                </Button>,
                <Button key="save" type="primary" loading={saving} onClick={() => void onSubmitTask()}>
                  保存
                </Button>,
              ]
            : [
                <Button key="add" type="primary" icon={<Plus size={14} />} onClick={openCreate}>
                  新增任务
                </Button>,
              ]
        }
      >
        {formOpen ? (
          <Form layout="vertical">
            <Form.Item label="名称">
              <Input value={name} onChange={(e) => setName(e.target.value)} placeholder="例如：上海电信" />
            </Form.Item>
            <div className="sh-adjust-row">
              <Form.Item label="协议">
                <Select value={probeType} onChange={(v) => setProbeType(v as LatencyProbeType)} options={TYPE_OPTIONS} />
              </Form.Item>
              <Form.Item label="探测间隔（秒）">
                <Input value={intervalSec} onChange={(e) => setIntervalSec(e.target.value)} inputMode="numeric" />
              </Form.Item>
            </div>
            <Form.Item label="目标地址">
              <Input
                value={target}
                onChange={(e) => setTarget(e.target.value)}
                placeholder={probeType === 'tcp' ? '202.96.209.133:53' : probeType === 'icmp' ? '1.1.1.1' : 'https://www.cloudflare.com'}
              />
            </Form.Item>
            <Form.Item label="适用范围">
              <div className="sh-lat-scope">
                <label className="sh-lat-switch">
                  <Switch size="small" checked={allServers} onChange={setAllServers} />
                  <span>全部服务器</span>
                </label>
                {!allServers && (
                  <Select
                    mode="multiple"
                    value={serverIDs}
                    onChange={(vals) => setServerIDs((vals as number[]).map(Number))}
                    placeholder="选择服务器"
                    options={servers.map((srv) => ({ value: srv.id, label: srv.name }))}
                  />
                )}
              </div>
            </Form.Item>
          </Form>
        ) : tasks.length === 0 ? (
          <div className="sh-port-empty">暂无全局监测任务</div>
        ) : (
          <div className="sh-lat-task-list">
            {tasks.map((t) => (
              <div className="sh-lat-task-row" key={t.id}>
                <div className="sh-lat-task-main">
                  <div className="sh-lat-task-title">
                    <strong>{t.name}</strong>
                    <span className="ui-tag">{t.type.toUpperCase()}</span>
                    <span className="sh-lat-task-meta">{t.all_servers ? '全部服务器' : `${t.server_ids?.length || 0} 台服务器`} · {t.interval_sec}s</span>
                  </div>
                  <div className="sh-lat-task-target">{t.target}</div>
                </div>
                <div className="sh-lat-task-ops">
                  <Switch size="small" checked={t.enabled} onChange={(v) => void onToggleTask(t, v)} />
                  <Button type="text" size="small" icon={<Pencil size={14} />} aria-label={`编辑 ${t.name}`} onClick={() => openEdit(t)} />
                  <Popconfirm title={`删除监测任务「${t.name}」？`} onConfirm={() => void onDeleteTask(t.id)}>
                    <Button type="text" size="small" icon={<Trash2 size={14} />} aria-label={`删除 ${t.name}`} />
                  </Popconfirm>
                </div>
              </div>
            ))}
          </div>
        )}
      </Modal>
    </section>
  )
}
