import { useCallback, useEffect, useMemo, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  ArrowUpDown,
  Box,
  Calendar,
  Clock,
  Cpu,
  Gauge,
  Layers,
  Monitor,
  Network,
  Settings2,
  SlidersHorizontal,
  Terminal,
} from 'lucide-react'
import { Button, Form, Grid, Input, Modal, Select, Table, message } from '../../../components/kit'
import { MODAL_SM } from '../../../components/kit/modal'
import { RequestState } from '../../../components/RequestState'
import {
  errMsg,
  getServerHostTraffic,
  getServerTraffic,
  isCanceledRequest,
  updateServerHostTrafficConfig,
} from '../../../lib/api'
import type {
  HostTrafficCalcMode,
  HostTrafficSeries,
  Server,
  TrafficPoint,
  TrafficPortSeries,
  TrafficRange,
  TrafficSeries,
} from '../../../lib/types'
import { formatBytes } from '../../../lib/util'
import { ProtocolTag, TrafficTrend } from './ServerTraffic'
import '../../../styles/server-host.css'
import '../../../styles/traffic-logs.css'

const GB = 1024 * 1024 * 1024
const TB = 1024 * GB

const RANGE_OPTIONS: { value: TrafficRange; label: string }[] = [
  { value: '1h', label: '1小时' },
  { value: '6h', label: '6小时' },
  { value: '24h', label: '1天' },
  { value: '7d', label: '7天' },
  { value: '30d', label: '30天' },
]

const CALC_MODE_SHORT: Record<HostTrafficCalcMode, string> = {
  both: '双向',
  upload: '仅上行',
  download: '仅下行',
  max: '单向较大值',
}

const CALC_MODE_OPTIONS: { value: HostTrafficCalcMode; label: string }[] = [
  { value: 'both', label: '双向（上行 + 下行）' },
  { value: 'upload', label: '仅上行（出站）' },
  { value: 'download', label: '仅下行（入站）' },
  { value: 'max', label: '单向较大值' },
]

const RESET_DAY_OPTIONS = Array.from({ length: 31 }, (_, i) => ({
  value: i + 1,
  label: `每月 ${i + 1} 日`,
}))

type PortRow = Pick<TrafficPortSeries, 'inbound_id' | 'tag' | 'port' | 'type' | 'upload' | 'download'>

const bytesSorter = <T extends { upload: number; download: number }>(key: 'upload' | 'download' | 'total') =>
  (a: T, b: T) => (key === 'total' ? a.upload + a.download - (b.upload + b.download) : a[key] - b[key])

function pct(used: number, total: number): number {
  if (!total || total <= 0) return 0
  return Math.max(0, Math.min(100, (used / total) * 100))
}

function barTone(percent: number, exceeded = false): string {
  if (exceeded || percent >= 90) return 'is-danger'
  if (percent >= 75) return 'is-warn'
  return ''
}

function formatRate(bytesPerSec: number): string {
  return `${formatBytes(bytesPerSec)}/s`
}

function formatDateUTC(iso?: string | null): string {
  if (!iso) return '—'
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return '—'
  return d.toISOString().slice(0, 10)
}

function formatUptime(seconds: number): string {
  if (!Number.isFinite(seconds) || seconds <= 0) return '—'
  const days = Math.floor(seconds / 86400)
  const hours = Math.floor((seconds % 86400) / 3600)
  const mins = Math.floor((seconds % 3600) / 60)
  if (days > 0) return `${days} 天 ${hours} 小时`
  if (hours > 0) return `${hours} 小时 ${mins} 分钟`
  return `${Math.max(1, mins)} 分钟`
}

function bytesToGBInput(bytes?: number): string {
  if (!bytes) return ''
  return Number((bytes / GB).toFixed(2)).toString()
}

export default function ServerHost({
  server,
  toolbar,
  onServerPatch,
}: {
  server: Server
  toolbar?: HTMLElement | null
  onServerPatch?: (patch: Partial<Server>) => void
}) {
  const screens = Grid.useBreakpoint()
  const compact = !screens.md

  const [range, setRange] = useState<TrafficRange>('24h')
  const [hostData, setHostData] = useState<HostTrafficSeries | null>(null)
  const [sbData, setSbData] = useState<TrafficSeries | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)

  const [hostLivePoints, setHostLivePoints] = useState<TrafficPoint[]>([])

  const [cfgOpen, setCfgOpen] = useState(false)
  const [cfgSaving, setCfgSaving] = useState(false)
  const [limitVal, setLimitVal] = useState('')
  const [limitUnit, setLimitUnit] = useState<'GB' | 'TB'>('GB')
  const [resetDay, setResetDay] = useState<number>(1)
  const [calcMode, setCalcMode] = useState<HostTrafficCalcMode>('both')
  const [adjustUpGB, setAdjustUpGB] = useState('')
  const [adjustDownGB, setAdjustDownGB] = useState('')

  const load = useCallback(async (signal?: AbortSignal) => {
    setError(null)
    try {
      const [nextHost, nextSb] = await Promise.all([
        getServerHostTraffic(server.id, range, signal),
        getServerTraffic(server.id, range, signal).catch((err) => {
          if (isCanceledRequest(err)) throw err
          return null
        }),
      ])
      if (signal?.aborted) return
      setHostData(nextHost)
      if (nextSb) setSbData(nextSb)
    } catch (err) {
      if (isCanceledRequest(err)) return
      setError(errMsg(err))
    } finally {
      if (!signal?.aborted) setLoading(false)
    }
  }, [server.id, range])

  useEffect(() => {
    setLoading(true)
    const controller = new AbortController()
    void load(controller.signal)
    const timer = window.setInterval(() => void load(), 15000)
    return () => {
      controller.abort()
      window.clearInterval(timer)
    }
  }, [load])

  const liveHostDown = server.host_traffic_download_rate ?? hostData?.download_rate ?? 0
  const liveHostUp = server.host_traffic_upload_rate ?? hostData?.upload_rate ?? 0

  useEffect(() => {
    setHostLivePoints([])
  }, [server.id])

  useEffect(() => {
    const pushPoint = () => {
      const nowISO = new Date().toISOString()
      setHostLivePoints((prev) => {
        const pt: TrafficPoint = {
          time: nowISO, upload: 0, download: 0,
          upload_rate: liveHostUp, download_rate: liveHostDown,
          tcp_connections: 0, udp_connections: 0,
        }
        return prev.length >= 60 ? [...prev.slice(prev.length - 59), pt] : [...prev, pt]
      })
    }
    pushPoint()
    const timer = window.setInterval(pushPoint, 3000)
    return () => window.clearInterval(timer)
  }, [liveHostUp, liveHostDown])

  const openConfigModal = useCallback(() => {
    const curLimit = hostData?.limit ?? server.host_traffic_limit ?? 0
    if (curLimit >= TB && curLimit % TB === 0) {
      setLimitUnit('TB')
      setLimitVal(String(curLimit / TB))
    } else if (curLimit > 0) {
      setLimitUnit('GB')
      setLimitVal(Number((curLimit / GB).toFixed(2)).toString())
    } else {
      setLimitUnit('GB')
      setLimitVal('')
    }
    setResetDay(hostData?.reset_day ?? server.host_traffic_reset_day ?? 1)
    setCalcMode(hostData?.calc_mode ?? server.host_traffic_calc_mode ?? 'both')
    setAdjustUpGB(bytesToGBInput(hostData?.adjust_upload))
    setAdjustDownGB(bytesToGBInput(hostData?.adjust_download))
    setCfgOpen(true)
  }, [hostData, server])

  const parseGBField = (raw: string, label: string): number | null => {
    const trimmed = raw.trim()
    if (trimmed === '') return 0
    const parsed = Number(trimmed)
    if (!Number.isFinite(parsed)) {
      message.error(`${label}必须是有效数字`)
      return null
    }
    return Math.round(parsed * GB)
  }

  const onSaveConfig = async () => {
    let limitBytes = 0
    const trimmedLimit = limitVal.trim()
    if (trimmedLimit !== '') {
      const parsed = Number(trimmedLimit)
      if (!Number.isFinite(parsed) || parsed < 0) {
        message.error('流量限额必须是大于等于 0 的数字')
        return
      }
      limitBytes = Math.round(parsed * (limitUnit === 'TB' ? TB : GB))
    }

    const adjustUpBytes = parseGBField(adjustUpGB, '出站流量补偿')
    if (adjustUpBytes === null) return
    const adjustDownBytes = parseGBField(adjustDownGB, '入站流量补偿')
    if (adjustDownBytes === null) return

    setCfgSaving(true)
    try {
      const updated = await updateServerHostTrafficConfig(
        server.id,
        {
          limit: limitBytes,
          reset_day: resetDay,
          calc_mode: calcMode,
          adjust_upload: adjustUpBytes,
          adjust_download: adjustDownBytes,
        },
        range,
      )
      setHostData(updated)
      onServerPatch?.({
        host_traffic_limit: updated.limit,
        host_traffic_reset_day: updated.reset_day,
        host_traffic_calc_mode: updated.calc_mode,
        host_traffic_adjust_upload: updated.adjust_upload,
        host_traffic_adjust_download: updated.adjust_download,
      })
      setCfgOpen(false)
      message.success('网络流量设置已保存')
    } catch (err) {
      message.error(errMsg(err))
    } finally {
      setCfgSaving(false)
    }
  }

  const onClearAdjust = async () => {
    setCfgSaving(true)
    try {
      const updated = await updateServerHostTrafficConfig(
        server.id,
        { adjust_upload: 0, adjust_download: 0 },
        range,
      )
      setHostData(updated)
      onServerPatch?.({ host_traffic_adjust_upload: 0, host_traffic_adjust_download: 0 })
      setAdjustUpGB('')
      setAdjustDownGB('')
      message.success('已清除本周期流量补偿')
    } catch (err) {
      message.error(errMsg(err))
    } finally {
      setCfgSaving(false)
    }
  }

  const cpuPercent = Math.max(0, Math.min(100, server.cpu_percent ?? 0))
  const memPct = pct(server.mem_used || 0, server.mem_total || 0)
  const swapUsed = server.swap_used || 0
  const swapTotal = server.swap_total || 0
  const swapPct = pct(swapUsed, swapTotal)
  const diskUsed = server.disk_used || 0
  const diskTotal = server.disk_total || 0
  const diskPct = pct(diskUsed, diskTotal)

  const interfacesText = useMemo(() => {
    if (hostData?.interfaces?.length) return hostData.interfaces.join(', ')
    if (server.host_traffic_interfaces) return server.host_traffic_interfaces.split(',').filter(Boolean).join(', ')
    return '—'
  }, [hostData?.interfaces, server.host_traffic_interfaces])

  const cpuDisplay = useMemo(() => {
    const model = server.cpu_model?.trim()
    const cores = server.cpu_cores ? `(${server.cpu_cores} 核)` : ''
    if (model && cores) return `${model} ${cores}`
    return model || cores || '—'
  }, [server.cpu_model, server.cpu_cores])

  const portRows: PortRow[] = useMemo(() => {
    if (!sbData?.ports) return []
    return sbData.ports.map((p) => ({
      inbound_id: p.inbound_id, tag: p.tag, port: p.port, type: p.type, upload: p.upload, download: p.download,
    }))
  }, [sbData])
  const unattributedUpload = sbData?.unattributed_upload ?? 0
  const unattributedDownload = sbData?.unattributed_download ?? 0
  const sbAvailable = !!sbData && (!!sbData.available || !!sbData.updated_at)

  const controls = (
    <div className="tr-actions">
      <Select
        size="small"
        className="tr-range sh-range-select"
        aria-label="时间范围"
        popupMatchSelectWidth={false}
        value={range}
        onChange={(v) => setRange(v as TrafficRange)}
        options={RANGE_OPTIONS}
      />
      <Button size="small" icon={<Settings2 size={14} />} onClick={openConfigModal}>
        流量设置
      </Button>
    </div>
  )

  const quotaPct = hostData && hostData.limit > 0 ? Math.min(100, hostData.usage_percent) : 0
  const maLegendLabel = range === '7d' || range === '30d' ? '7 日均值' : '均值'
  const hasAdjust = (hostData?.adjust_upload ?? 0) !== 0 || (hostData?.adjust_download ?? 0) !== 0

  return (
    <div className="sh-page">
      {toolbar ? createPortal(controls, toolbar) : <div className="tr-tab-toolbar">{controls}</div>}

      <div className="sh-meters" aria-label="服务器资源状态">
        <div className="sh-meter">
          <div className="sh-meter-head">
            <span>CPU</span>
            <span>负载 {(server.load1 ?? 0).toFixed(2)}</span>
          </div>
          <div className="sh-meter-val">{cpuPercent.toFixed(1)}%</div>
          <div className="sh-bar">
            <div className={`sh-bar-fill ${barTone(cpuPercent)}`} style={{ width: `${cpuPercent}%` }} />
          </div>
          <div className="sh-meter-sub">{server.cpu_cores ? `${server.cpu_cores} vCPU` : '—'}</div>
        </div>

        <div className="sh-meter">
          <div className="sh-meter-head">
            <span>内存</span>
            <span>{memPct.toFixed(0)}%</span>
          </div>
          <div className="sh-meter-val">{server.mem_total ? `${memPct.toFixed(1)}%` : '—'}</div>
          <div className="sh-bar">
            <div className={`sh-bar-fill ${barTone(memPct)}`} style={{ width: `${memPct}%` }} />
          </div>
          <div className="sh-meter-sub">
            {server.mem_total ? `${formatBytes(server.mem_used)} / ${formatBytes(server.mem_total)}` : '—'}
          </div>
        </div>

        <div className="sh-meter">
          <div className="sh-meter-head">
            <span>Swap</span>
            <span>{swapTotal ? `${swapPct.toFixed(0)}%` : '未启用'}</span>
          </div>
          <div className="sh-meter-val">{swapTotal ? `${swapPct.toFixed(1)}%` : '0%'}</div>
          <div className="sh-bar">
            <div className={`sh-bar-fill ${barTone(swapPct)}`} style={{ width: `${swapPct}%` }} />
          </div>
          <div className="sh-meter-sub">
            {swapTotal ? `${formatBytes(swapUsed)} / ${formatBytes(swapTotal)}` : '0 B / 0 B'}
          </div>
        </div>

        <div className="sh-meter">
          <div className="sh-meter-head">
            <span>硬盘</span>
            <span>{diskTotal ? `${diskPct.toFixed(0)}%` : '—'}</span>
          </div>
          <div className="sh-meter-val">{diskTotal ? `${diskPct.toFixed(1)}%` : '—'}</div>
          <div className="sh-bar">
            <div className={`sh-bar-fill ${barTone(diskPct)}`} style={{ width: `${diskPct}%` }} />
          </div>
          <div className="sh-meter-sub">
            {diskTotal ? `${formatBytes(diskUsed)} / ${formatBytes(diskTotal)}` : '—'}
          </div>
        </div>
      </div>

      <div className="sh-two-col">
        <section className="sh-card" aria-label="基础参数">
          <div className="sh-card-head">
            <h3>基础参数</h3>
          </div>
          <div className="sh-tile-stack">
            <div className="sh-tile">
              <div className="sh-tile-top">
                <span className="sh-tile-k"><Cpu size={13} />CPU</span>
              </div>
              <div className="sh-tile-v is-mono" title={cpuDisplay}>{cpuDisplay}</div>
            </div>

            <div className="sh-tile-row sh-tile-row-2">
              <div className="sh-tile">
                <div className="sh-tile-top">
                  <span className="sh-tile-k"><Monitor size={13} />系统</span>
                </div>
                <div className="sh-tile-v" title={server.os || '—'}>{server.os || '—'}</div>
              </div>
              <div className="sh-tile">
                <div className="sh-tile-top">
                  <span className="sh-tile-k"><Terminal size={13} />内核版本</span>
                </div>
                <div className="sh-tile-v is-mono" title={server.kernel || '—'}>{server.kernel || '—'}</div>
              </div>
            </div>

            <div className="sh-tile-row sh-tile-row-3">
              <div className="sh-tile">
                <div className="sh-tile-top">
                  <span className="sh-tile-k"><Layers size={13} />架构</span>
                </div>
                <div className="sh-tile-v is-mono">{server.arch || '—'}</div>
              </div>
              <div className="sh-tile">
                <div className="sh-tile-top">
                  <span className="sh-tile-k"><Box size={13} />虚拟化</span>
                </div>
                <div className="sh-tile-v">{server.virtualization || '—'}</div>
              </div>
              <div className="sh-tile">
                <div className="sh-tile-top">
                  <span className="sh-tile-k"><Clock size={13} />运行时长</span>
                </div>
                <div className="sh-tile-v">{server.uptime ? formatUptime(server.uptime) : '—'}</div>
              </div>
            </div>
          </div>
        </section>

        <section className="sh-card" aria-label="网络信息">
          <div className="sh-card-head">
            <h3>网络信息</h3>
            {hostData?.exceeded && <span className="sh-quota-badge">已超限</span>}
          </div>
          <div className="sh-tile-stack">
            <div className="sh-tile">
              {hostData && hostData.limit > 0 && (
                <div
                  className={`sh-tile-fill ${barTone(quotaPct, hostData.exceeded)}`}
                  style={{ width: `${quotaPct}%` }}
                />
              )}
              <div className="sh-tile-top">
                <span className="sh-tile-k"><ArrowUpDown size={13} />总流量</span>
                <span className="sh-tile-extra">
                  ↑ {formatBytes(hostData?.cycle_upload ?? 0)} · ↓ {formatBytes(hostData?.cycle_download ?? 0)}
                </span>
              </div>
              <div className={`sh-tile-v is-lg ${hostData?.exceeded ? 'is-exceeded' : ''}`}>
                {formatBytes(hostData?.cycle_used ?? 0)}
                <span className="sh-tile-v-sub">
                  / {hostData && hostData.limit > 0 ? `${formatBytes(hostData.limit)} (${hostData.usage_percent.toFixed(1)}%)` : '不限'}
                </span>
              </div>
            </div>

            <div className="sh-tile-row sh-tile-row-2">
              <div className="sh-tile">
                <div className="sh-tile-top">
                  <span className="sh-tile-k"><Gauge size={13} />网络速率</span>
                </div>
                <div className="sh-rate-pair">
                  <span className="sh-rate-up">↑ {formatRate(liveHostUp)}</span>
                  <span className="sh-rate-down">↓ {formatRate(liveHostDown)}</span>
                </div>
              </div>
              <div className="sh-tile">
                <div className="sh-tile-top">
                  <span className="sh-tile-k"><Network size={13} />监听网卡</span>
                </div>
                <div className="sh-tile-v is-mono">{interfacesText}</div>
              </div>
            </div>

            <div className="sh-tile-row sh-tile-row-2">
              <div className="sh-tile">
                <div className="sh-tile-top">
                  <span className="sh-tile-k"><Calendar size={13} />重置周期</span>
                </div>
                <div className="sh-tile-v">
                  每月 {hostData?.reset_day ?? server.host_traffic_reset_day ?? 1} 日 · {formatDateUTC(hostData?.next_reset)}
                </div>
              </div>
              <div className="sh-tile">
                <div className="sh-tile-top">
                  <span className="sh-tile-k"><SlidersHorizontal size={13} />统计方式</span>
                </div>
                <div className="sh-tile-v">
                  {CALC_MODE_SHORT[hostData?.calc_mode ?? server.host_traffic_calc_mode ?? 'both']}
                </div>
              </div>
            </div>
          </div>
        </section>
      </div>

      <RequestState loading={loading} error={error} hasData={!!hostData} onRetry={() => void load()}>
        <div className="tr-grid" style={{ marginBottom: 0 }}>
          <section className="sh-card tr-panel" aria-label="实时速度">
            <div className="tr-panel-head">
              <h3>实时速度</h3>
              <div className="tr-legend">
                <span><i className="tr-legend-download" />下载</span>
                <span><i className="tr-legend-upload" />上传</span>
              </div>
            </div>
            <TrafficTrend points={hostLivePoints} range="15m" stepSeconds={3} mode="rate" />
          </section>

          <section className="sh-card tr-panel" aria-label="历史用量">
            <div className="tr-panel-head">
              <h3>
                历史用量
                <span className="tr-panel-note">
                  ↓ {formatBytes(hostData?.total_download ?? 0)} · ↑ {formatBytes(hostData?.total_upload ?? 0)}
                </span>
              </h3>
              <div className="tr-legend">
                <span><i className="tr-legend-download" />下载</span>
                <span><i className="tr-legend-upload" />上传</span>
                <span><i className="tr-legend-ma" />{maLegendLabel}</span>
              </div>
            </div>
            {hostData && hostData.points.length > 0 ? (
              <TrafficTrend
                points={hostData.points}
                range={range}
                stepSeconds={hostData.step_seconds}
                mode="usage"
              />
            ) : (
              <div className="tr-chart-empty">暂无流量数据</div>
            )}
          </section>
        </div>
      </RequestState>

      {sbData && sbAvailable && (
        <Table<PortRow>
          className="tr-port-table"
          rowKey="inbound_id"
          size="middle"
          tableLayout="fixed"
          scroll={{ x: compact ? 600 : undefined }}
          dataSource={portRows}
          locale={{ emptyText: '暂无入站' }}
          columns={[
            { title: '标签', dataIndex: 'tag', width: compact ? 130 : undefined, ellipsis: true, render: (v: string) => <span className="tr-tag-name">{v}</span> },
            { title: '协议', dataIndex: 'type', width: compact ? 100 : 130, render: (value: string) => <ProtocolTag type={value} /> },
            { title: '端口', dataIndex: 'port', width: compact ? 76 : 100, sorter: (a, b) => a.port - b.port, render: (v: number) => <span className="mono">{v}</span> },
            { title: '下载', dataIndex: 'download', align: 'right', width: compact ? 104 : 140, sorter: bytesSorter('download'), render: (v: number) => <span className="mono">{formatBytes(v)}</span> },
            { title: '上传', dataIndex: 'upload', align: 'right', width: compact ? 104 : 140, sorter: bytesSorter('upload'), render: (v: number) => <span className="mono muted">{formatBytes(v)}</span> },
            {
              title: '合计', align: 'right', width: compact ? 110 : 150, sorter: bytesSorter('total'), defaultSortOrder: 'descend',
              render: (_: unknown, r) => <span className="mono tr-strong">{formatBytes(r.upload + r.download)}</span>,
            },
          ]}
          summary={() => (unattributedUpload + unattributedDownload > 0 ? (
            <Table.Summary fixed>
              <Table.Summary.Row className="tr-summary-row">
                <Table.Summary.Cell index={0}><span className="muted">未归属</span></Table.Summary.Cell>
                <Table.Summary.Cell index={1}><span className="faint">—</span></Table.Summary.Cell>
                <Table.Summary.Cell index={2}><span className="faint">—</span></Table.Summary.Cell>
                <Table.Summary.Cell index={3} align="right"><span className="mono">{formatBytes(unattributedDownload)}</span></Table.Summary.Cell>
                <Table.Summary.Cell index={4} align="right"><span className="mono muted">{formatBytes(unattributedUpload)}</span></Table.Summary.Cell>
                <Table.Summary.Cell index={5} align="right"><span className="mono tr-strong">{formatBytes(unattributedUpload + unattributedDownload)}</span></Table.Summary.Cell>
              </Table.Summary.Row>
            </Table.Summary>
          ) : null)}
        />
      )}

      <Modal
        open={cfgOpen}
        title="流量设置"
        width={MODAL_SM}
        onCancel={() => setCfgOpen(false)}
        footer={[
          hasAdjust ? (
            <Button key="clear" disabled={cfgSaving} onClick={() => void onClearAdjust()}>
              清除补偿
            </Button>
          ) : null,
          <Button key="cancel" disabled={cfgSaving} onClick={() => setCfgOpen(false)}>
            取消
          </Button>,
          <Button key="save" type="primary" loading={cfgSaving} onClick={() => void onSaveConfig()}>
            保存
          </Button>,
        ]}
      >
        <Form layout="vertical">
          <Form.Item label="流量限额">
            <div className="sh-form-row">
              <Input
                value={limitVal}
                onChange={(e) => setLimitVal(e.target.value)}
                placeholder="留空或 0 为不限"
                inputMode="decimal"
              />
              <Select
                value={limitUnit}
                onChange={(v) => setLimitUnit(v as 'GB' | 'TB')}
                options={[
                  { value: 'GB', label: 'GB' },
                  { value: 'TB', label: 'TB' },
                ]}
              />
            </div>
          </Form.Item>

          <Form.Item label="每月重置日期 (UTC)">
            <Select
              value={resetDay}
              onChange={(v) => setResetDay(Number(v))}
              options={RESET_DAY_OPTIONS}
            />
          </Form.Item>

          <Form.Item label="流量统计方式">
            <Select
              value={calcMode}
              onChange={(v) => setCalcMode(v as HostTrafficCalcMode)}
              options={CALC_MODE_OPTIONS}
            />
          </Form.Item>

          <Form.Item label="本周期流量补偿">
            <div className="sh-adjust-row">
              <label className="sh-adjust-field">
                <span>出站</span>
                <Input
                  value={adjustUpGB}
                  onChange={(e) => setAdjustUpGB(e.target.value)}
                  placeholder="0"
                  inputMode="decimal"
                  suffix="GB"
                />
              </label>
              <label className="sh-adjust-field">
                <span>入站</span>
                <Input
                  value={adjustDownGB}
                  onChange={(e) => setAdjustDownGB(e.target.value)}
                  placeholder="0"
                  inputMode="decimal"
                  suffix="GB"
                />
              </label>
            </div>
          </Form.Item>
        </Form>
      </Modal>
    </div>
  )
}
