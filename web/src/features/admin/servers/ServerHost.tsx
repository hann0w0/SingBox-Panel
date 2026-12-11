import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import {
  Activity,
  ArrowUpDown,
  Box,
  Calendar,
  Clock,
  Cpu,
  Download,
  Eye,
  EyeOff,
  Gauge,
  Globe,
  Info,
  Layers,
  Monitor,
  Network,
  Package,
  Pencil,
  RotateCw,
  Settings,
  SlidersHorizontal,
  Terminal,
} from 'lucide-react'
import { Button, Form, Input, Modal, Select, message } from '../../../components/kit'
import { Popover, PopoverContent, PopoverTrigger } from '../../../components/ui/popover'
import { MODAL_SM } from '../../../components/kit/modal'
import { RequestState } from '../../../components/RequestState'
import {
  errMsg,
  getServerHostTraffic,
  getServerTraffic,
  isCanceledRequest,
  updateServer,
  updateServerHostTrafficConfig,
} from '../../../lib/api'
import type {
  HostTrafficCalcMode,
  HostTrafficSeries,
  Server,
  TrafficPortSeries,
  TrafficRange,
  TrafficSeries,
} from '../../../lib/types'
import { copyToClipboard, formatBytes } from '../../../lib/util'
import { useForegroundInterval } from '../../../hooks/useForegroundInterval'
import { ProtocolTag, TrafficTrend } from './ServerTraffic'
import LatencyCard from './LatencyCard'
import '../../../styles/server-host.css'
import '../../../styles/traffic-logs.css'

const GB = 1024 * 1024 * 1024
const TB = 1024 * GB

const RANGE_OPTIONS: { value: TrafficRange; label: string }[] = [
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

const MASK_ADDR_KEY = 'singbox-panel:mask-node-addr'

function readMaskedAddrPref(): boolean {
  try {
    return typeof localStorage !== 'undefined' && localStorage.getItem(MASK_ADDR_KEY) === '1'
  } catch {
    return false
  }
}

function maskIPv4(ip: string): string {
  const parts = ip.split('.')
  if (parts.length !== 4) return '•••.•••.•••.•••'
  return `${parts[0]}.*.*.${parts[3]}`
}

function maskIPv6(ip: string): string {
  const parts = ip.split(':').filter(Boolean)
  if (parts.length <= 2) return '••••:••••'
  return `${parts[0]}:••••:${parts[parts.length - 1]}`
}

function maskDomain(domain: string): string {
  const parts = domain.split('.')
  if (parts.length >= 3) return `***.${parts.slice(-2).join('.')}`
  if (parts.length === 2) return `${parts[0].slice(0, 1)}***.${parts[1]}`
  return '***'
}

function MiniRangeSwitch({
  value,
  onChange,
  label,
}: {
  value: TrafficRange
  onChange: (next: TrafficRange) => void
  label: string
}) {
  return (
    <div className="sh-mini-range" role="tablist" aria-label={label}>
      {RANGE_OPTIONS.map((opt) => (
        <button
          key={opt.value}
          type="button"
          role="tab"
          aria-selected={value === opt.value}
          className={`sh-mini-range-btn${value === opt.value ? ' is-active' : ''}`}
          onClick={() => onChange(opt.value)}
        >
          {opt.label}
        </button>
      ))}
    </div>
  )
}

export default function ServerHost({
  server,
  busy = '',
  onServerPatch,
  onInstallSingbox,
  onRestartSingbox,
  onInstallAgent,
}: {
  server: Server
  busy?: string
  toolbar?: HTMLElement | null
  onServerPatch?: (patch: Partial<Server>) => void
  onInstallSingbox?: () => void
  onRestartSingbox?: () => void
  onInstallAgent?: () => void
}) {
  const [usageRange, setUsageRange] = useState<TrafficRange>('24h')
  const [portRange, setPortRange] = useState<TrafficRange>('24h')
  const [hostData, setHostData] = useState<HostTrafficSeries | null>(null)
  const [usageData, setUsageData] = useState<TrafficSeries | null>(null)
  const [portData, setPortData] = useState<TrafficSeries | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)

  const [cfgOpen, setCfgOpen] = useState(false)
  const [cfgSaving, setCfgSaving] = useState(false)
  const [limitVal, setLimitVal] = useState('')
  const [limitUnit, setLimitUnit] = useState<'GB' | 'TB'>('GB')
  const [resetDay, setResetDay] = useState<number>(1)
  const [calcMode, setCalcMode] = useState<HostTrafficCalcMode>('both')
  const [adjustUpGB, setAdjustUpGB] = useState('')
  const [adjustDownGB, setAdjustDownGB] = useState('')
  const [maskAddr, setMaskAddr] = useState<boolean>(readMaskedAddrPref)
  const [domainOpen, setDomainOpen] = useState(false)
  const [domainVal, setDomainVal] = useState('')
  const [domainSaving, setDomainSaving] = useState(false)

  const toggleMaskAddr = useCallback(() => {
    setMaskAddr((prev) => {
      const next = !prev
      try {
        localStorage.setItem(MASK_ADDR_KEY, next ? '1' : '0')
      } catch {
        // Ignore storage restrictions.
      }
      return next
    })
  }, [])

  const copyTileValue = useCallback((value: string) => {
    void copyToClipboard(value)
      .then(() => message.success('已复制'))
      .catch(() => message.error('复制失败'))
  }, [])

  const openDomainModal = useCallback(() => {
    setDomainVal(server.address || '')
    setDomainOpen(true)
  }, [server.address])

  const onSaveDomain = async () => {
    const nextAddress = domainVal.trim()
    setDomainSaving(true)
    try {
      await updateServer(server.id, {
        name: server.name,
        address: nextAddress,
        remark: server.remark || '',
        traffic_reset_day: server.traffic_reset_day || 1,
      })
      onServerPatch?.({ address: nextAddress })
      setDomainOpen(false)
      message.success('域名已保存')
    } catch (err) {
      message.error(errMsg(err))
    } finally {
      setDomainSaving(false)
    }
  }

  const hostCtrlRef = useRef<AbortController | null>(null)
  const usageCtrlRef = useRef<AbortController | null>(null)
  const portsCtrlRef = useRef<AbortController | null>(null)

  const loadHost = useCallback(async (signal?: AbortSignal, quiet = false) => {
    if (!quiet) setError(null)
    try {
      const nextHost = await getServerHostTraffic(server.id, '24h', signal)
      if (signal?.aborted) return
      setError(null)
      setHostData(nextHost)
    } catch (err) {
      if (isCanceledRequest(err)) return
      if (quiet && typeof document !== 'undefined' && document.hidden) return
      setError(errMsg(err))
    } finally {
      if (!signal?.aborted) setLoading(false)
    }
  }, [server.id])

  const loadUsage = useCallback(async (signal?: AbortSignal) => {
    try {
      const next = await getServerTraffic(server.id, usageRange, signal)
      if (signal?.aborted) return
      setUsageData(next)
    } catch (err) {
      if (isCanceledRequest(err)) return
    }
  }, [server.id, usageRange])

  const loadPorts = useCallback(async (signal?: AbortSignal) => {
    try {
      const next = await getServerTraffic(server.id, portRange, signal)
      if (signal?.aborted) return
      setPortData(next)
    } catch (err) {
      if (isCanceledRequest(err)) return
    }
  }, [server.id, portRange])

  useEffect(() => {
    setLoading(true)
    const controller = new AbortController()
    hostCtrlRef.current = controller
    void loadHost(controller.signal)
    return () => {
      controller.abort()
      if (hostCtrlRef.current === controller) hostCtrlRef.current = null
    }
  }, [loadHost])

  useEffect(() => {
    const controller = new AbortController()
    usageCtrlRef.current = controller
    void loadUsage(controller.signal)
    return () => {
      controller.abort()
      if (usageCtrlRef.current === controller) usageCtrlRef.current = null
    }
  }, [loadUsage])

  useEffect(() => {
    const controller = new AbortController()
    portsCtrlRef.current = controller
    void loadPorts(controller.signal)
    return () => {
      controller.abort()
      if (portsCtrlRef.current === controller) portsCtrlRef.current = null
    }
  }, [loadPorts])

  useForegroundInterval(() => {
    if (hostCtrlRef.current) void loadHost(hostCtrlRef.current.signal, true)
  }, 15000)

  useForegroundInterval(() => {
    if (usageCtrlRef.current) void loadUsage(usageCtrlRef.current.signal)
  }, 30000)

  useForegroundInterval(() => {
    if (portsCtrlRef.current) void loadPorts(portsCtrlRef.current.signal)
  }, 30000)

  const liveHostDown = server.host_traffic_download_rate ?? hostData?.download_rate ?? 0
  const liveHostUp = server.host_traffic_upload_rate ?? hostData?.upload_rate ?? 0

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
        '24h',
      )
      setHostData(updated)
      onServerPatch?.({
        traffic_reset_day: updated.reset_day,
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
        '24h',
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
    if (model && server.cpu_cores) return `${model} (${server.cpu_cores} 核)`
    if (model) return model
    if (server.cpu_cores) return `${server.cpu_cores} 核`
    return '—'
  }, [server.cpu_model, server.cpu_cores])

  const portRows: PortRow[] = useMemo(() => {
    if (!portData?.ports) return []
    return portData.ports
      .map((p) => ({
        inbound_id: p.inbound_id, tag: p.tag, port: p.port, type: p.type, upload: p.upload, download: p.download,
      }))
      .sort((a, b) => (b.upload + b.download) - (a.upload + a.download))
  }, [portData])
  const unattributedUpload = portData?.unattributed_upload ?? 0
  const unattributedDownload = portData?.unattributed_download ?? 0

  const quotaPct = hostData && hostData.limit > 0 ? Math.min(100, hostData.usage_percent) : 0
  const hasAdjust = (hostData?.adjust_upload ?? 0) !== 0 || (hostData?.adjust_download ?? 0) !== 0

  return (
    <div className="sh-page">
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
              <div className="sh-tile-v is-mono is-wrap" title={cpuDisplay}>{cpuDisplay}</div>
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
            <div className="sh-card-head-ops">
              {hostData?.exceeded && <span className="sh-quota-badge">已超限</span>}
              <Button
                type="text"
                size="small"
                icon={<Settings size={15} />}
                aria-label="流量设置"
                onClick={openConfigModal}
              />
            </div>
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

            <div className="sh-tile-row sh-tile-row-2 sh-m-stack">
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

      <div className="sh-two-col">
        <section className="sh-card" aria-label="节点信息">
          <div className="sh-card-head">
            <h3>节点信息</h3>
            <div className="sh-card-head-ops sh-card-head-icons">
              <Button
                type="text"
                size="small"
                icon={maskAddr ? <EyeOff size={15} /> : <Eye size={15} />}
                title={maskAddr ? '显示 IP 与域名' : '脱敏 IP 与域名'}
                aria-label={maskAddr ? '显示 IP 与域名' : '脱敏 IP 与域名'}
                aria-pressed={maskAddr}
                onClick={toggleMaskAddr}
              />
              {onRestartSingbox && (
                <Button
                  type="text"
                  size="small"
                  icon={<RotateCw size={15} />}
                  title="重启 sing-box"
                  aria-label="重启 sing-box"
                  loading={busy === 'restart'}
                  disabled={!server.online || !server.singbox_installed || (!!busy && busy !== 'restart')}
                  onClick={onRestartSingbox}
                />
              )}
              {onInstallSingbox && (
                <Button
                  type="text"
                  size="small"
                  icon={<Download size={15} />}
                  title={server.singbox_installed ? '安装 / 升级 sing-box' : '安装 sing-box'}
                  aria-label={server.singbox_installed ? '安装 / 升级 sing-box' : '安装 sing-box'}
                  disabled={!!busy}
                  onClick={onInstallSingbox}
                />
              )}
              {onInstallAgent && (
                <Button
                  type="text"
                  size="small"
                  icon={<Terminal size={15} />}
                  title={server.online ? '同步 / 升级 Agent' : '安装 Agent'}
                  aria-label={server.online ? '同步 / 升级 Agent' : '安装 Agent'}
                  loading={busy === 'agent'}
                  disabled={!!busy && busy !== 'agent'}
                  onClick={onInstallAgent}
                />
              )}
            </div>
          </div>
          <div className="sh-tile-stack">
            <div className="sh-tile-row sh-tile-row-2">
              <div className="sh-tile">
                <div className="sh-tile-top">
                  <span className="sh-tile-k"><Package size={13} />sing-box</span>
                </div>
                <div className="sh-tile-v is-mono">
                  {server.singbox_installed ? (server.singbox_version || '—') : '未安装'}
                  {server.singbox_has_update && server.singbox_latest_version && (
                    <span className="sh-tile-v-sub">↑ {server.singbox_latest_version}</span>
                  )}
                </div>
              </div>
              <div className="sh-tile">
                <div className="sh-tile-top">
                  <span className="sh-tile-k"><Clock size={13} />运行时长</span>
                </div>
                <div className="sh-tile-v">
                  {!server.singbox_installed
                    ? '—'
                    : !server.online || !server.singbox_active
                      ? '已停止'
                      : server.singbox_uptime
                        ? formatUptime(server.singbox_uptime)
                        : '运行中'}
                </div>
              </div>
            </div>

            <div className="sh-tile-row sh-tile-row-2 sh-m-stack">
              <div className="sh-tile">
                <div className="sh-tile-top">
                  <span className="sh-tile-k"><Activity size={13} />Agent</span>
                </div>
                <div className="sh-tile-v is-mono">
                  {server.agent_version || '—'}
                  {server.online && server.agent_has_update && server.agent_latest_version && (
                    <span className="sh-tile-v-sub">↑ {server.agent_latest_version}</span>
                  )}
                </div>
              </div>
              <div
                className={`sh-tile${server.address?.trim() ? ' is-copyable' : ''}`}
                role={server.address?.trim() ? 'button' : undefined}
                tabIndex={server.address?.trim() ? 0 : undefined}
                title={server.address?.trim() ? (maskAddr ? '点击复制域名' : `点击复制域名：${server.address.trim()}`) : undefined}
                aria-label={server.address?.trim() ? '复制域名' : undefined}
                onClick={() => {
                  const addr = server.address?.trim()
                  if (addr) copyTileValue(addr)
                }}
                onKeyDown={(e) => {
                  const addr = server.address?.trim()
                  if (addr && (e.key === 'Enter' || e.key === ' ')) {
                    e.preventDefault()
                    copyTileValue(addr)
                  }
                }}
              >
                <div className="sh-tile-top">
                  <span className="sh-tile-k"><Globe size={13} />域名</span>
                  <button
                    type="button"
                    className="sh-tile-action"
                    title="编辑域名"
                    aria-label="编辑域名"
                    onClick={(e) => {
                      e.stopPropagation()
                      openDomainModal()
                    }}
                  >
                    <Pencil size={12} />
                  </button>
                </div>
                <div className="sh-tile-v is-mono">
                  {server.address?.trim() ? (maskAddr ? maskDomain(server.address.trim()) : server.address.trim()) : '—'}
                </div>
              </div>
            </div>

            <div className="sh-tile-row sh-tile-row-2 sh-m-stack">
              {server.public_ip?.trim() ? (
                <button
                  type="button"
                  className="sh-tile is-copyable"
                  title={maskAddr ? '点击复制 IPv4' : `点击复制 IPv4：${server.public_ip.trim()}`}
                  aria-label="复制 IPv4"
                  onClick={() => copyTileValue(server.public_ip.trim())}
                >
                  <div className="sh-tile-top">
                    <span className="sh-tile-k"><Network size={13} />IPv4</span>
                  </div>
                  <div className="sh-tile-v is-mono">{maskAddr ? maskIPv4(server.public_ip.trim()) : server.public_ip.trim()}</div>
                </button>
              ) : (
                <div className="sh-tile">
                  <div className="sh-tile-top">
                    <span className="sh-tile-k"><Network size={13} />IPv4</span>
                  </div>
                  <div className="sh-tile-v is-mono">—</div>
                </div>
              )}
              {server.public_ipv6?.trim() ? (
                <button
                  type="button"
                  className="sh-tile is-copyable"
                  title={maskAddr ? '点击复制 IPv6' : `点击复制 IPv6：${server.public_ipv6.trim()}`}
                  aria-label="复制 IPv6"
                  onClick={() => copyTileValue((server.public_ipv6 || '').trim())}
                >
                  <div className="sh-tile-top">
                    <span className="sh-tile-k"><Network size={13} />IPv6</span>
                  </div>
                  <div className="sh-tile-v is-mono">{maskAddr ? maskIPv6(server.public_ipv6.trim()) : server.public_ipv6.trim()}</div>
                </button>
              ) : (
                <div className="sh-tile">
                  <div className="sh-tile-top">
                    <span className="sh-tile-k"><Network size={13} />IPv6</span>
                  </div>
                  <div className="sh-tile-v is-mono">—</div>
                </div>
              )}
            </div>
          </div>
        </section>

        <LatencyCard serverId={server.id} />
      </div>

      <RequestState loading={loading} error={error} hasData={!!hostData} onRetry={() => void loadHost()}>
        <div className="sh-two-col">
          <section className="sh-card tr-panel" aria-label="历史用量">
            <div className="sh-card-head">
              <h3>历史用量</h3>
              <div className="sh-card-head-ops">
                <MiniRangeSwitch
                  label="历史用量时间范围"
                  value={usageRange}
                  onChange={setUsageRange}
                />
              </div>
            </div>
            {usageData && usageData.points.length > 0 ? (
              <TrafficTrend
                points={usageData.points}
                range={usageRange}
                stepSeconds={usageData.step_seconds}
                mode="usage"
              />
            ) : (
              <div className="tr-chart-empty">暂无流量数据</div>
            )}
          </section>

          <section className="sh-card" aria-label="端口流量">
            <div className="sh-card-head">
              <h3>
                端口流量
                <Popover>
                  <PopoverTrigger asChild>
                    <button type="button" className="sh-hint-btn" aria-label="端口流量统计口径说明">
                      <Info className="sh-hint-icon" aria-hidden="true" />
                    </button>
                  </PopoverTrigger>
                  <PopoverContent align="start" side="bottom" className="ui-popover sh-hint-popover">
                    按 sing-box 代理连接单向（1x）统计；宿主机网卡双向流量约为其 2 倍。
                  </PopoverContent>
                </Popover>
              </h3>
              <div className="sh-card-head-ops">
                <MiniRangeSwitch
                  label="端口流量时间范围"
                  value={portRange}
                  onChange={setPortRange}
                />
              </div>
            </div>
            {portRows.length > 0 || unattributedUpload + unattributedDownload > 0 ? (
              <div className="sh-port-scroll">
                <table className="sh-port-table">
                  <thead>
                    <tr>
                      <th style={{ width: '26%' }}>标签</th>
                      <th style={{ width: '22%' }}>协议</th>
                      <th className="is-num" style={{ width: '17%' }}>入站</th>
                      <th className="is-num" style={{ width: '17%' }}>出站</th>
                      <th className="is-num" style={{ width: '18%' }}>总和</th>
                    </tr>
                  </thead>
                  <tbody>
                    {portRows.map((row) => (
                      <tr key={row.inbound_id}>
                        <td className="sh-port-name" title={row.tag}>{row.tag}</td>
                        <td><ProtocolTag type={row.type} /></td>
                        <td className="is-num">{formatBytes(row.download)}</td>
                        <td className="is-num is-muted">{formatBytes(row.upload)}</td>
                        <td className="is-num is-strong">{formatBytes(row.upload + row.download)}</td>
                      </tr>
                    ))}
                    {unattributedUpload + unattributedDownload > 0 && (
                      <tr>
                        <td className="is-muted">未归属</td>
                        <td className="is-muted">—</td>
                        <td className="is-num">{formatBytes(unattributedDownload)}</td>
                        <td className="is-num is-muted">{formatBytes(unattributedUpload)}</td>
                        <td className="is-num is-strong">{formatBytes(unattributedUpload + unattributedDownload)}</td>
                      </tr>
                    )}
                  </tbody>
                </table>
              </div>
            ) : (
              <div className="sh-port-empty">暂无端口流量</div>
            )}
          </section>
        </div>
      </RequestState>

      <Modal
        open={domainOpen}
        title={`编辑 ${server.name} 域名`}
        width={MODAL_SM}
        onCancel={() => setDomainOpen(false)}
        onOk={() => void onSaveDomain()}
        confirmLoading={domainSaving}
      >
        <Form layout="vertical" onFinish={() => void onSaveDomain()}>
          <Form.Item label="域名">
            <Input
              value={domainVal}
              onChange={(e) => setDomainVal(e.target.value)}
              placeholder="留空则使用服务器公网 IP"
              autoFocus
            />
          </Form.Item>
        </Form>
      </Modal>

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
