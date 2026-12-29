import { useCallback, useMemo, useState } from 'react'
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
  RotateCw,
  Settings,
  SlidersHorizontal,
  Terminal,
} from 'lucide-react'
import { Button } from '../../../components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '../../../components/ui/dialog'
import { Input } from '../../../components/ui/input'
import { Label } from '../../../components/ui/label'
import { Popover, PopoverContent, PopoverTrigger } from '../../../components/ui/popover'
import { SimpleSelect } from '../../../components/ui/simple-select'
import { message } from '../../../components/ui/toast'
import { RequestState } from '../../../components/RequestState'
import {
  errMsg,
  getServerHostTraffic,
  getServerTraffic,
  updateServerHostTrafficConfig,
} from '../../../lib/api'
import type {
  HostTrafficCalcMode,
  LiveLatencyEvent,
  Server,
  TrafficRange,
} from '../../../lib/types'
import { copyToClipboard, formatBytes, formatTrafficLimitInput, parseTrafficLimitInput } from '../../../lib/util'
import { formatDateYMD } from '../../../lib/time'
import { useForegroundQuery } from '../../../hooks/useForegroundQuery'
import { ProtocolTag, TrafficTrend } from './ServerTraffic'
import LatencyCard from './LatencyCard'
import '../../../styles/server-host.css'
import '../../../styles/traffic-logs.css'

const GB = 1024 * 1024 * 1024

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
  value: String(i + 1),
  label: `${i + 1} 日`,
}))

const RESET_HOUR_OPTIONS = Array.from({ length: 24 }, (_, i) => ({
  value: String(i),
  label: `${String(i).padStart(2, '0')}:00`,
}))

const PROVIDER_TIMEZONE_OPTIONS: { value: string; label: string; short: string }[] = [
  { value: 'UTC', label: 'UTC (UTC+0)', short: 'UTC' },
  { value: 'Asia/Shanghai', label: '北京 / 上海 (UTC+8)', short: 'UTC+8' },
  { value: 'Asia/Hong_Kong', label: '香港 (UTC+8)', short: 'UTC+8' },
  { value: 'Asia/Singapore', label: '新加坡 (UTC+8)', short: 'UTC+8' },
  { value: 'Asia/Tokyo', label: '东京 (UTC+9)', short: 'UTC+9' },
  { value: 'America/Los_Angeles', label: '洛杉矶 (UTC-8)', short: 'PST/PDT' },
  { value: 'America/New_York', label: '纽约 (UTC-5)', short: 'EST/EDT' },
  { value: 'Europe/London', label: '伦敦 (UTC+0)', short: 'UTC+0' },
  { value: 'Europe/Berlin', label: '法兰克福 (UTC+1)', short: 'UTC+1' },
  { value: 'Europe/Amsterdam', label: '阿姆斯特丹 (UTC+1)', short: 'UTC+1' },
]

interface TrafficDetailRow {
  key: string
  label: string
  title: string
  type: string
  upload: number
  download: number
}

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

function formatResetDateInTz(iso?: string | null, tz?: string): string {
  const zone = tz?.trim() || 'UTC'
  const ymd = formatDateYMD(iso, zone)
  if (!ymd) return '—'
  const preset = PROVIDER_TIMEZONE_OPTIONS.find((opt) => opt.value === zone)
  return `${ymd} ${preset?.short ?? zone}`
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
  liveLatency = null,
  onServerPatch,
  onInstallSingbox,
  onRestartSingbox,
  onInstallAgent,
}: {
  server: Server
  busy?: string
  toolbar?: HTMLElement | null
  liveLatency?: LiveLatencyEvent | null
  onServerPatch?: (patch: Partial<Server>) => void
  onInstallSingbox?: () => void
  onRestartSingbox?: () => void
  onInstallAgent?: () => void
}) {
  const [usageRange, setUsageRange] = useState<TrafficRange>('24h')
  const [portRange, setPortRange] = useState<TrafficRange>('24h')

  const [cfgOpen, setCfgOpen] = useState(false)
  const [cfgSaving, setCfgSaving] = useState(false)
  const [limitVal, setLimitVal] = useState('')
  const [resetDay, setResetDay] = useState<number>(1)
  const [resetHour, setResetHour] = useState<number>(0)
  const [resetTimezone, setResetTimezone] = useState<string>('UTC')
  const [calcMode, setCalcMode] = useState<HostTrafficCalcMode>('both')
  const [adjustUpGB, setAdjustUpGB] = useState('')
  const [adjustDownGB, setAdjustDownGB] = useState('')
  const [maskAddr, setMaskAddr] = useState<boolean>(readMaskedAddrPref)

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

  const host = useForegroundQuery(useCallback((signal: AbortSignal) =>
    getServerHostTraffic(server.id, '24h', signal), [server.id]), 15000)
  const usage = useForegroundQuery(useCallback((signal: AbortSignal) =>
    getServerTraffic(server.id, usageRange, signal), [server.id, usageRange]), 30000)
  const separatePortQuery = portRange !== usageRange
  const separatePorts = useForegroundQuery(useCallback((signal: AbortSignal) =>
    getServerTraffic(server.id, portRange, signal), [server.id, portRange]), 30000, separatePortQuery)
  const ports = separatePortQuery ? separatePorts : usage
  const { data: hostData, loading, error } = host
  const usageData = usage.data
  const portData = ports.data

  const liveHostDown = server.host_traffic_download_rate ?? hostData?.download_rate ?? 0
  const liveHostUp = server.host_traffic_upload_rate ?? hostData?.upload_rate ?? 0

  const openConfigModal = useCallback(() => {
    const curLimit = hostData?.limit ?? server.host_traffic_limit ?? 0
    setLimitVal(formatTrafficLimitInput(curLimit))
    setResetDay(hostData?.reset_day ?? server.host_traffic_reset_day ?? 1)
    setResetHour(hostData?.reset_hour ?? server.host_traffic_reset_hour ?? 0)
    setResetTimezone(hostData?.timezone || server.host_traffic_timezone || 'UTC')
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
    const limitBytes = parseTrafficLimitInput(limitVal)
    if (limitBytes === null) {
      message.error('流量限额格式无效，例如 1000G 或 1TB')
      return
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
          reset_hour: resetHour,
          timezone: resetTimezone,
          calc_mode: calcMode,
          adjust_upload: adjustUpBytes,
          adjust_download: adjustDownBytes,
        },
        '24h',
      )
      host.replace(updated)
      onServerPatch?.({
        traffic_reset_day: updated.reset_day,
        host_traffic_limit: updated.limit,
        host_traffic_reset_day: updated.reset_day,
        host_traffic_reset_hour: updated.reset_hour ?? 0,
        host_traffic_timezone: updated.timezone,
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
      host.replace(updated)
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

  const detailRows: TrafficDetailRow[] = useMemo(() => {
    if (!portData?.ports) return []
    const rows: TrafficDetailRow[] = []
    for (const p of portData.ports) {
      if (p.users && p.users.length > 0) {
        for (const u of p.users) {
          rows.push({
            key: `${p.inbound_id}-u-${u.user_id}`,
            label: u.email,
            title: `${u.email} · ${p.tag}`,
            type: p.type,
            upload: u.upload,
            download: u.download,
          })
        }
      } else {
        rows.push({
          key: `p-${p.inbound_id}`,
          label: p.tag,
          title: p.tag,
          type: p.type,
          upload: p.upload,
          download: p.download,
        })
      }
    }
    return rows.sort((a, b) => (b.upload + b.download) - (a.upload + a.download))
  }, [portData])
  const unattributedUpload = portData?.unattributed_upload ?? 0
  const unattributedDownload = portData?.unattributed_download ?? 0

  const quotaPct = hostData && hostData.limit > 0 ? Math.min(100, hostData.usage_percent) : 0
  const hasAdjust = (hostData?.adjust_upload ?? 0) !== 0 || (hostData?.adjust_download ?? 0) !== 0
  const activeResetDay = hostData?.reset_day ?? server.host_traffic_reset_day ?? 1
  const activeResetHour = hostData?.reset_hour ?? server.host_traffic_reset_hour ?? 0
  const activeResetSchedule = activeResetHour > 0
    ? `每月 ${activeResetDay} 日 ${String(activeResetHour).padStart(2, '0')}:00`
    : `每月 ${activeResetDay} 日`
  const activeResetTz = hostData?.timezone || server.host_traffic_timezone || 'UTC'
  const timezoneOptions = useMemo(() => {
    const base = PROVIDER_TIMEZONE_OPTIONS.map(({ value, label }) => ({ value, label }))
    if (resetTimezone && !base.some((opt) => opt.value === resetTimezone)) {
      return [...base, { value: resetTimezone, label: resetTimezone }]
    }
    return base
  }, [resetTimezone])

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
                variant="ghost"
                size="icon-sm"
                className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                aria-label="流量设置"
                onClick={openConfigModal}
              >
                <Settings size={15} />
              </Button>
            </div>
          </div>
          <div className="sh-tile-stack">
            <div className="sh-tile">
              {hostData && hostData.limit > 0 && (
                <div
                  className="sh-tile-fill"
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

            <div className="sh-tile">
              <div className="sh-tile-top">
                <span className="sh-tile-k"><Gauge size={13} />网络速率</span>
              </div>
              <div className="sh-rate-pair">
                <span className="sh-rate-up">↑ {formatRate(liveHostUp)}</span>
                <span className="sh-rate-down">↓ {formatRate(liveHostDown)}</span>
              </div>
            </div>

            <div className="sh-tile-row sh-tile-row-3">
              <div className="sh-tile">
                <div className="sh-tile-top">
                  <span className="sh-tile-k"><Network size={13} />监听网卡</span>
                </div>
                <div className="sh-tile-v is-mono">{interfacesText}</div>
              </div>
              <div className="sh-tile">
                <div className="sh-tile-top">
                  <span className="sh-tile-k"><Calendar size={13} />重置周期</span>
                </div>
                <div className="sh-tile-v" title={`${activeResetSchedule} · ${formatResetDateInTz(hostData?.next_reset, activeResetTz)}`}>
                  {activeResetSchedule} · {formatResetDateInTz(hostData?.next_reset, activeResetTz)}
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
                variant="ghost"
                size="icon-sm"
                className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                title={maskAddr ? '显示 IP 与域名' : '脱敏 IP 与域名'}
                aria-label={maskAddr ? '显示 IP 与域名' : '脱敏 IP 与域名'}
                aria-pressed={maskAddr}
                onClick={toggleMaskAddr}
              >
                {maskAddr ? <EyeOff size={15} /> : <Eye size={15} />}
              </Button>
              {onRestartSingbox && (
                <Button
                  variant="ghost"
                  size="icon-sm"
                  className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                  title="重启 sing-box"
                  aria-label="重启 sing-box"
                  loading={busy === 'restart'}
                  disabled={!server.online || !server.singbox_installed || (!!busy && busy !== 'restart')}
                  onClick={onRestartSingbox}
                >
                  {busy !== 'restart' && <RotateCw size={15} />}
                </Button>
              )}
              {onInstallSingbox && (
                <Button
                  variant="ghost"
                  size="icon-sm"
                  className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                  title={server.singbox_installed ? '安装 / 升级 sing-box' : '安装 sing-box'}
                  aria-label={server.singbox_installed ? '安装 / 升级 sing-box' : '安装 sing-box'}
                  disabled={!!busy}
                  onClick={onInstallSingbox}
                >
                  <Download size={15} />
                </Button>
              )}
              {onInstallAgent && (
                <Button
                  variant="ghost"
                  size="icon-sm"
                  className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                  title={server.online ? '同步 / 升级 Agent' : '安装 Agent'}
                  aria-label={server.online ? '同步 / 升级 Agent' : '安装 Agent'}
                  loading={busy === 'agent'}
                  disabled={!!busy && busy !== 'agent'}
                  onClick={onInstallAgent}
                >
                  {busy !== 'agent' && <Terminal size={15} />}
                </Button>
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

            <div className="sh-tile-row sh-tile-row-2">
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
              {server.address?.trim() ? (
                <button
                  type="button"
                  className="sh-tile is-copyable"
                  title={maskAddr ? '点击复制域名' : `点击复制域名：${server.address.trim()}`}
                  aria-label="复制域名"
                  onClick={() => copyTileValue(server.address.trim())}
                >
                  <div className="sh-tile-top">
                    <span className="sh-tile-k"><Globe size={13} />域名</span>
                  </div>
                  <div className="sh-tile-v is-mono">{maskAddr ? maskDomain(server.address.trim()) : server.address.trim()}</div>
                </button>
              ) : (
                <div className="sh-tile">
                  <div className="sh-tile-top">
                    <span className="sh-tile-k"><Globe size={13} />域名</span>
                  </div>
                  <div className="sh-tile-v is-mono">—</div>
                </div>
              )}
            </div>

            <div className="sh-tile-row sh-tile-row-2">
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

        <LatencyCard serverId={server.id} liveLatency={liveLatency} />
      </div>

      <RequestState loading={loading} error={error} hasData={!!hostData} onRetry={host.refresh}>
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
            <RequestState error={usage.error} loading={usage.loading && !usageData} hasData={Boolean(usageData)} onRetry={usage.refresh}>
              {usageData && usageData.points.length > 0 ? (
                <TrafficTrend
                  points={usageData.points}
                  range={usageRange}
                  stepSeconds={usageData.step_seconds}
                  mode="usage"
                  timezone={usageData.timezone}
                />
              ) : (
                <div className="tr-chart-empty">暂无流量数据</div>
              )}
            </RequestState>
          </section>

          <section className="sh-card" aria-label="流量详情">
            <div className="sh-card-head">
              <h3>
                流量详情
                <Popover>
                  <PopoverTrigger asChild>
                    <button type="button" className="sh-hint-btn" aria-label="流量详情统计口径说明">
                      <Info className="sh-hint-icon" aria-hidden="true" />
                    </button>
                  </PopoverTrigger>
                  <PopoverContent align="start" side="bottom" className="ui-popover sh-hint-popover">
                    按 sing-box 代理连接单向（1x）统计；宿主机网卡双向流量约为其 2 倍。多用户入站按用户拆分展示。
                  </PopoverContent>
                </Popover>
              </h3>
              <div className="sh-card-head-ops">
                <MiniRangeSwitch
                  label="流量详情时间范围"
                  value={portRange}
                  onChange={setPortRange}
                />
              </div>
            </div>
            <RequestState error={ports.error} loading={ports.loading && !portData} hasData={Boolean(portData)} onRetry={ports.refresh}>
              {detailRows.length > 0 || unattributedUpload + unattributedDownload > 0 ? (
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
                      {detailRows.map((row) => (
                        <tr key={row.key}>
                          <td className="sh-port-name" title={row.title}>{row.label}</td>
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
                <div className="sh-port-empty">暂无流量数据</div>
              )}
            </RequestState>
          </section>
        </div>
      </RequestState>

      <Dialog open={cfgOpen} onOpenChange={(next) => { if (!next && !cfgSaving) setCfgOpen(false) }}>
        <DialogContent className="gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[520px]">
          <DialogHeader>
            <DialogTitle className="text-[15px] font-semibold">流量设置</DialogTitle>
          </DialogHeader>
          <form
            className="space-y-4"
            onSubmit={(e) => {
              e.preventDefault()
              void onSaveConfig()
            }}
          >
            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label htmlFor="sh-traffic-limit">流量限额</Label>
                <Input
                  id="sh-traffic-limit"
                  value={limitVal}
                  onChange={(e) => setLimitVal(e.target.value)}
                  placeholder="如 1000G / 1TB，空为不限"
                />
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="sh-calc-mode">统计方式</Label>
                <SimpleSelect
                  id="sh-calc-mode"
                  aria-label="统计方式"
                  value={calcMode}
                  onValueChange={(v) => setCalcMode(v as HostTrafficCalcMode)}
                  options={CALC_MODE_OPTIONS}
                />
              </div>
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="space-y-1.5">
                <Label htmlFor="sh-reset-day">每月重置</Label>
                <div className="grid grid-cols-2 gap-2">
                  <SimpleSelect
                    id="sh-reset-day"
                    aria-label="每月重置日期"
                    value={String(resetDay)}
                    onValueChange={(v) => setResetDay(Number(v))}
                    options={RESET_DAY_OPTIONS}
                  />
                  <SimpleSelect
                    id="sh-reset-hour"
                    aria-label="每月重置时刻"
                    value={String(resetHour)}
                    onValueChange={(v) => setResetHour(Number(v))}
                    options={RESET_HOUR_OPTIONS}
                  />
                </div>
              </div>
              <div className="space-y-1.5">
                <Label htmlFor="sh-reset-timezone">商家时区</Label>
                <SimpleSelect
                  id="sh-reset-timezone"
                  aria-label="商家时区"
                  value={resetTimezone}
                  onValueChange={setResetTimezone}
                  options={timezoneOptions}
                />
              </div>
            </div>

            <div className="space-y-1.5">
              <Label>流量补偿</Label>
              <div className="sh-adjust-row">
                <label className="sh-adjust-field">
                  <span>出站</span>
                  <div className="relative">
                    <Input
                      className="pr-9"
                      value={adjustUpGB}
                      onChange={(e) => setAdjustUpGB(e.target.value)}
                      placeholder="0"
                      inputMode="decimal"
                    />
                    <span className="pointer-events-none absolute right-2.5 top-1/2 -translate-y-1/2 text-xs text-muted-foreground">GB</span>
                  </div>
                </label>
                <label className="sh-adjust-field">
                  <span>入站</span>
                  <div className="relative">
                    <Input
                      className="pr-9"
                      value={adjustDownGB}
                      onChange={(e) => setAdjustDownGB(e.target.value)}
                      placeholder="0"
                      inputMode="decimal"
                    />
                    <span className="pointer-events-none absolute right-2.5 top-1/2 -translate-y-1/2 text-xs text-muted-foreground">GB</span>
                  </div>
                </label>
              </div>
            </div>

            <DialogFooter>
              {hasAdjust && (
                <Button type="button" variant="outline" disabled={cfgSaving} onClick={() => void onClearAdjust()}>
                  清除补偿
                </Button>
              )}
              <Button type="button" variant="outline" disabled={cfgSaving} onClick={() => setCfgOpen(false)}>
                取消
              </Button>
              <Button type="submit" loading={cfgSaving}>
                保存
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>
    </div>
  )
}
