import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import {
  Alert,
  Button,
  Form,
  Grid,
  Modal,
  Select,
  Switch,
  Table,
  Tooltip,
  Typography,
  message,
} from '../../../components/kit'
import {
  Copy,
  Trash2,
  Pencil,
  ChevronsUpDown,
  Plus,
  RotateCw,
} from 'lucide-react'
import { Link, useNavigate, useParams } from 'react-router-dom'
import {
  applyRawConfig,
  resetConfigOverlay,
  applyServerConfig,
  deleteInbound,
  deleteOutbound,
  deleteRule,
  errMsg,
  getServer,
  importConfig,
  startSingboxInstallJob,
  waitForSingboxInstallJob,
  isCanceledRequest,
  listOutbounds,
  listRules,
  listServerAuthUsers,
  remoteConfig,
  reorderInbounds,
  reorderOutbounds,
  reorderRules,
  serviceAction,
  setFinalOutbound,
  testOutbound,
  uninstallAgent,
  uninstallSingbox,
  updateAgent,
  updateInbound,
  updateRule,
} from '../../../lib/api'
import type { ImportSummary, OutboundTest } from '../../../lib/api'
import type { ServerAuthUser } from '../../../lib/api'
import { applyWithToast, isConfigApplyResult, showConfigApplyResult } from '../../../lib/configApply'
import type { Inbound, Outbound, RouteRule, Server } from '../../../lib/types'
import InboundForm from './InboundForm'
import { OutboundForm, RuleForm } from './RoutingForms'
import { ConfigEditorModal, ImportPreviewModal, InstallSingboxModal } from './ServerDialogs'
import { NodeFormatsExportModal } from './NodeFormatsModal'
import { ServerOverviewCard } from './ServerOverviewCard'
import { useTableRowReorder } from './useTableRowReorder'
import ServerHost from './ServerHost'
import ServerTraffic from './ServerTraffic'
import Logs from '../logs/Logs'
import { useHostMonitorEnabled } from '../../../lib/monitorSettings'
import { copyToClipboard } from '../../../lib/util'
import { formatHostPort } from '../../../lib/nodeAddress'
import { Pills, Status, StatusDetail } from '../../../components/kit/Page'
import '../../../styles/server-detail.css'
import { RequestState } from '../../../components/RequestState'
import { MODAL_MD } from '../../../components/kit/modal'
import { formatProtocolLabel } from '../../../lib/protocols'
import { useSSE, type SSEMessage } from '../../../hooks/useSSE'
import { mergeServerLiveStatus, parseServerLiveStatus } from './liveServerStatus'
import { parseServerId } from '../../../lib/serverNavigation'

function ProtocolTag({ type }: { type: string }) {
  return <span className="ui-tag">{formatProtocolLabel(type) || type}</span>
}

const DETAIL_SECTIONS = ['host', 'inbounds', 'outbounds', 'rules', 'traffic', 'logs'] as const
type DetailSection = typeof DETAIL_SECTIONS[number]

export default function ServerDetail() {
  const screens = Grid.useBreakpoint()
  const { id, section: sectionParam } = useParams()
  const navigate = useNavigate()
  const hostMonitorEnabled = useHostMonitorEnabled()
  const defaultSection: DetailSection = hostMonitorEnabled ? 'host' : 'inbounds'
  const validSection = !sectionParam || (DETAIL_SECTIONS as readonly string[]).includes(sectionParam)
  const rawSection: DetailSection = (DETAIL_SECTIONS as readonly string[]).includes(sectionParam || '') ? sectionParam as DetailSection : defaultSection
  const section: DetailSection = hostMonitorEnabled
    ? (rawSection === 'traffic' ? 'host' : rawSection)
    : (rawSection === 'host' ? 'inbounds' : rawSection)
  const parsedSid = parseServerId(id)
  const sid = parsedSid ?? 0
  const [server, setServer] = useState<Server | null>(null)
  const onSSEMessage = useCallback((msg: SSEMessage) => {
    const patch = parseServerLiveStatus(msg)
    if (!patch) return
    setServer((prev) => (prev && prev.id === patch.server_id ? mergeServerLiveStatus(prev, patch) : prev))
  }, [])
  const liveEnabled = parsedSid !== null && section !== 'logs' && section !== 'traffic'
  useSSE(liveEnabled ? `/api/admin/servers/${sid}/traffic/live` : '', liveEnabled, onSSEMessage)
  const [pageLoading, setPageLoading] = useState(parsedSid !== null)
  const [loadError, setLoadError] = useState<string | null>(parsedSid === null ? '服务器不存在' : null)
  const [sectionError, setSectionError] = useState<string | null>(null)
  const [install, setInstall] = useState('')
  const [busy, setBusy] = useState('')
  const [formOpen, setFormOpen] = useState(false)
  useEffect(() => {
    if (parsedSid === null) return
    if ((hostMonitorEnabled && sectionParam === 'traffic') || (!hostMonitorEnabled && sectionParam === 'host') || !validSection) {
      navigate(`/admin/servers/${parsedSid}`, { replace: true })
    }
  }, [parsedSid, hostMonitorEnabled, sectionParam, validSection, navigate])

  useEffect(() => {
    if (!formOpen || parsedSid === null) return
    const controller = new AbortController()
    const refresh = async () => {
      try {
        const result = await getServer(sid, controller.signal)
        if (controller.signal.aborted) return
        setServer((previous) => previous?.id === sid ? { ...previous, ipv4_available: result.server.ipv4_available, ipv6_available: result.server.ipv6_available } : previous)
      } catch {
        // Keep the last known IPv4/IPv6 capability on transient poll errors so
        // an open inbound form does not lose IPv6 controls during a brief blip.
      }
    }
    void refresh()
    const timer = window.setInterval(() => void refresh(), 10000)
    return () => { controller.abort(); window.clearInterval(timer) }
  }, [formOpen, sid])
  const [editing, setEditing] = useState<Inbound | null>(null)
  const [installForm] = Form.useForm()
  const [installOpen, setInstallOpen] = useState(false)
  const [cfgOpen, setCfgOpen] = useState(false)
  const [cfgText, setCfgText] = useState('')
  const [cfgPreview, setCfgPreview] = useState(true)
  const [cfgLoading, setCfgLoading] = useState(false)
  const [cfgSaving, setCfgSaving] = useState(false)
  const [cfgResetting, setCfgResetting] = useState(false)
  const [cfgSessionID, setCfgSessionID] = useState(0)
  const cfgSessionRef = useRef<{
    serverID: number
    request: AbortController | null
    saving: boolean
  } | null>(null)

  // 节点格式弹窗状态
  const [fmtOpen, setFmtOpen] = useState(false)

  const [outbounds, setOutbounds] = useState<Outbound[]>([])
  const [rules, setRules] = useState<RouteRule[]>([])
  const [routeUsers, setRouteUsers] = useState<ServerAuthUser[]>([])
  const [routeUsersError, setRouteUsersError] = useState<string | null>(null)
  const [obOpen, setObOpen] = useState(false)
  const [obEditing, setObEditing] = useState<Outbound | null>(null)
  const [ruleOpen, setRuleOpen] = useState(false)
  const [ruleEditing, setRuleEditing] = useState<RouteRule | null>(null)
  const [importOpen, setImportOpen] = useState(false)
  const [importSum, setImportSum] = useState<ImportSummary | null>(null)
  const [importing, setImporting] = useState(false)
  const [obTests, setObTests] = useState<Record<number, OutboundTest>>({})
  const [testing, setTesting] = useState<Set<number>>(() => new Set())
  const [tabToolbar, setTabToolbar] = useState<HTMLDivElement | null>(null)

  const loadAbortRef = useRef<AbortController | null>(null)
  const routeUsersAbortRef = useRef<AbortController | null>(null)
  const loadGenerationRef = useRef(0)
  const routeUsersGenerationRef = useRef(0)
  const delayedLoadsRef = useRef<Set<number>>(new Set())
  const scopedControllersRef = useRef<Set<AbortController>>(new Set())
  const currentSIDRef = useRef(sid)
  currentSIDRef.current = sid

  const [sortAnnouncement, setSortAnnouncement] = useState('')

  const reloadOnReorderError = useRef<() => void>(() => {})

  const inboundReorder = useTableRowReorder<Inbound>({
    sid,
    currentSIDRef,
    onApply: (next) => setServer((prev) => (prev && prev.id === sid ? { ...prev, inbounds: next } : prev)),
    onSave: reorderInbounds,
    onError: (error) => {
      message.error(errMsg(error))
      reloadOnReorderError.current()
    },
    onAnnounce: setSortAnnouncement,
    getLabel: (ib) => `入站 ${ib.tag}`,
    transform: (items) => items.map((ib, idx) => ({ ...ib, sort: idx * 10 })),
  })

  const outboundReorder = useTableRowReorder<Outbound>({
    sid,
    currentSIDRef,
    onApply: setOutbounds,
    onSave: reorderOutbounds,
    onError: (error) => {
      message.error(errMsg(error))
      reloadOnReorderError.current()
    },
    onAnnounce: setSortAnnouncement,
    getLabel: (ob) => `出站 ${ob.tag}`,
    transform: (items) => items.map((ob, idx) => ({ ...ob, sort: idx * 10 })),
  })

  const ruleReorder = useTableRowReorder<RouteRule>({
    sid,
    currentSIDRef,
    onApply: setRules,
    onSave: reorderRules,
    onSaved: (targetSID, result, isFinal) => {
      const applyResult = result as { config_dirty?: boolean }
      if (typeof applyResult?.config_dirty === 'boolean') {
        setServer((prev) => (prev && prev.id === targetSID ? { ...prev, config_dirty: applyResult.config_dirty } : prev))
      }
      // Only the final queued order needs a toast; intermediate responses are
      // implementation details of a rapid sequence of drag operations.
      if (isFinal && isConfigApplyResult(result)) showConfigApplyResult(result)
    },
    onError: (error) => {
      message.error(errMsg(error))
      reloadOnReorderError.current()
    },
    onAnnounce: setSortAnnouncement,
    getLabel: (rule, from) => rule.remark?.trim() || rule.outbound || `第 ${from + 1} 条规则`,
    transform: (items) => items.map((rule, idx) => ({ ...rule, sort: idx * 10 })),
  })

  const scopedController = () => {
    const controller = new AbortController()
    scopedControllersRef.current.add(controller)
    return controller
  }

  const releaseScopedController = (controller: AbortController) => {
    scopedControllersRef.current.delete(controller)
  }

  const invalidateConfigEditor = useCallback(() => {
    const session = cfgSessionRef.current
    cfgSessionRef.current = null
    session?.request?.abort()
  }, [])

  useLayoutEffect(() => invalidateConfigEditor, [sid, invalidateConfigEditor])

  const closeConfigEditor = () => {
    invalidateConfigEditor()
    setCfgOpen(false)
    setCfgLoading(false)
    setCfgSaving(false)
  }

  const loadRouteUsers = useCallback(() => {
    if (parsedSid === null) return
    const targetSID = parsedSid
    if (currentSIDRef.current !== targetSID) return
    routeUsersAbortRef.current?.abort()
    const controller = new AbortController()
    const generation = ++routeUsersGenerationRef.current
    routeUsersAbortRef.current = controller
    setRouteUsersError(null)
    void listServerAuthUsers(targetSID, controller.signal)
      .then((users) => {
        if (!controller.signal.aborted && generation === routeUsersGenerationRef.current && currentSIDRef.current === targetSID) {
          setRouteUsers(users)
        }
      })
      .catch((error) => {
        if (!controller.signal.aborted && !isCanceledRequest(error) && generation === routeUsersGenerationRef.current && currentSIDRef.current === targetSID) {
          setRouteUsersError(errMsg(error))
        }
      })
      .finally(() => {
        if (routeUsersAbortRef.current === controller) routeUsersAbortRef.current = null
      })
  }, [parsedSid])

  const load = useCallback(async () => {
    if (parsedSid === null) {
      setServer(null)
      setPageLoading(false)
      setLoadError('服务器不存在')
      return
    }
    const targetSID = parsedSid
    if (currentSIDRef.current !== targetSID) return
    loadAbortRef.current?.abort()
    routeUsersAbortRef.current?.abort()
    routeUsersGenerationRef.current += 1
    const controller = new AbortController()
    const generation = ++loadGenerationRef.current
    loadAbortRef.current = controller
    const inboundOrderGeneration = inboundReorder.generation()
    const outboundOrderGeneration = outboundReorder.generation()
    const ruleOrderGeneration = ruleReorder.generation()
    setPageLoading(true)
    setLoadError(null)
    try {
      const d = await getServer(targetSID, controller.signal)
      if (generation !== loadGenerationRef.current || currentSIDRef.current !== targetSID) return
      if (inboundOrderGeneration === inboundReorder.generation()) {
        inboundReorder.sync(d.server.inbounds || [])
        setServer(d.server)
      } else {
        setServer((prev) => (prev && prev.id === targetSID ? { ...d.server, inbounds: prev.inbounds } : d.server))
      }
      setInstall(d.install_command)
      const [outboundRows, ruleRows] = await Promise.allSettled([
        listOutbounds(targetSID, controller.signal),
        listRules(targetSID, controller.signal),
      ])
      if (generation !== loadGenerationRef.current || currentSIDRef.current !== targetSID) return
      if (outboundRows.status === 'fulfilled' && outboundOrderGeneration === outboundReorder.generation()) {
        outboundReorder.sync(outboundRows.value)
        setOutbounds(outboundRows.value)
      }
      if (ruleRows.status === 'fulfilled' && ruleOrderGeneration === ruleReorder.generation()) {
        ruleReorder.sync(ruleRows.value)
        setRules(ruleRows.value)
      }
      loadRouteUsers()
      const failures = [
        outboundRows.status === 'rejected' ? `出站：${errMsg(outboundRows.reason)}` : '',
        ruleRows.status === 'rejected' ? `规则：${errMsg(ruleRows.reason)}` : '',
      ].filter(Boolean)
      setSectionError(failures.length > 0 ? failures.join('；') : null)
    } catch (error) {
      if (!isCanceledRequest(error) && generation === loadGenerationRef.current) setLoadError(errMsg(error))
      throw error
    } finally {
      if (generation === loadGenerationRef.current) {
        loadAbortRef.current = null
        setPageLoading(false)
      }
    }
  }, [inboundReorder.generation, inboundReorder.sync, loadRouteUsers, outboundReorder.generation, outboundReorder.sync, parsedSid, ruleReorder.generation, ruleReorder.sync])

  reloadOnReorderError.current = () => {
    void load().catch(() => {})
  }

  const scheduleLoad = useCallback((delay: number) => {
    const targetSID = sid
    const timer = window.setTimeout(() => {
      delayedLoadsRef.current.delete(timer)
      if (currentSIDRef.current !== targetSID) return
      void load().catch((error) => {
        if (!isCanceledRequest(error)) message.error(errMsg(error))
      })
    }, delay)
    delayedLoadsRef.current.add(timer)
  }, [load, sid])


  useEffect(() => {
    setServer(null)
    setOutbounds([])
    setRules([])
    setRouteUsers([])
    setRouteUsersError(null)
    inboundReorder.reset()
    outboundReorder.reset()
    ruleReorder.reset()
    setCfgOpen(false)
    setCfgText('')
    setCfgLoading(false)
    setCfgSaving(false)
    setFmtOpen(false)
    setImportOpen(false)
    setImportSum(null)
    setImporting(false)
    setFormOpen(false)
    setEditing(null)
    setObOpen(false)
    setObEditing(null)
    setRuleOpen(false)
    setRuleEditing(null)
    setBusy('')
    setTesting(new Set())
    setObTests({})
    void load().catch((error) => {
      if (!isCanceledRequest(error)) message.error(errMsg(error))
    })
    return () => {
      loadGenerationRef.current += 1
      routeUsersGenerationRef.current += 1
      loadAbortRef.current?.abort()
      routeUsersAbortRef.current?.abort()
      for (const controller of scopedControllersRef.current) controller.abort()
      scopedControllersRef.current.clear()
      for (const timer of delayedLoadsRef.current) window.clearTimeout(timer)
      delayedLoadsRef.current.clear()
      inboundReorder.reset()
      outboundReorder.reset()
      ruleReorder.reset()
    }
  }, [inboundReorder.reset, load, outboundReorder.reset, ruleReorder.reset])

  const outboundTags = outbounds.map((o) => o.tag)
  const inboundTags = (server?.inbounds || []).map((i) => i.tag)

  const onSetFinal = (v: string) => run('final', () => setFinalOutbound(sid, v), 'final 出站已更新')

  const onApplyConfig = async () => {
    const targetSID = sid
    if (currentSIDRef.current !== targetSID || busy) return
    setBusy('apply-config')
    try {
      const saved = await applyWithToast('apply-config', () => applyServerConfig(targetSID), '配置下发中')
      if (saved && currentSIDRef.current === targetSID) void loadCurrentServer()
    } finally {
      if (currentSIDRef.current === targetSID) setBusy('')
    }
  }

  // Import: preview what the server's own config.json contains, then adopt it.
  const openImport = async () => {
    const targetSID = sid
    const controller = scopedController()
    setBusy('import')
    try {
      const r = await importConfig(targetSID, { dry_run: true }, controller.signal)
      if (currentSIDRef.current !== targetSID) return
      setImportSum(r.summary)
      setImportOpen(true)
    } catch (e) {
      if (!controller.signal.aborted && currentSIDRef.current === targetSID) message.error(errMsg(e))
    } finally {
      releaseScopedController(controller)
      if (currentSIDRef.current === targetSID) setBusy('')
    }
  }
  const doImport = async () => {
    const targetSID = sid
    if (currentSIDRef.current !== targetSID) return
    setImporting(true)
    try {
      await importConfig(targetSID, {})
      if (currentSIDRef.current !== targetSID) return
      message.success('已导入到面板')
      setImportOpen(false)
      void load().catch(() => {})
    } catch (e) {
      if (currentSIDRef.current === targetSID) message.error(errMsg(e))
    } finally {
      if (currentSIDRef.current === targetSID) setImporting(false)
    }
  }

  // Reachability is measured from the node, not from the panel.
  const runTest = async (o: Outbound) => {
    if (testing.has(o.id)) return
    const targetSID = sid
    const controller = scopedController()
    setTesting((prev) => new Set(prev).add(o.id))
    try {
      const r = await testOutbound(targetSID, o.id, controller.signal)
      if (currentSIDRef.current !== targetSID) return
      setObTests((prev) => ({ ...prev, [o.id]: r }))
      // Successful results stay in the fixed-width connectivity cell. This
      // avoids a second transient notification while the administrator tests
      // several outbounds in sequence.
      if (r.inconclusive) {
        message.info(`${o.tag}：${r.note || '无法直接探测端口'}`)
      } else if (!r.ok) {
        message.error(`${o.tag} 不通：${r.error || '连接失败'}`)
      }
    } catch (e) {
      if (!controller.signal.aborted && currentSIDRef.current === targetSID) message.error(errMsg(e))
    } finally {
      releaseScopedController(controller)
      if (currentSIDRef.current === targetSID) {
        setTesting((prev) => {
          const next = new Set(prev)
          next.delete(o.id)
          return next
        })
      }
    }
  }

  // The install command is long and wraps badly inline, so it lives behind a
  // button and is shown (and copied) in a dialog instead.
  const showInstallCmd = (command = install) =>
    Modal.info({
      title: '安装 / 升级 Agent',
      width: MODAL_MD,
      content: (
        <div>
          
          <div style={{ position: 'relative' }}>
            <pre
              style={{
                background: 'var(--console-surface)',
                border: '1px solid var(--console-border)',
                borderRadius: 6,
                padding: '12px 14px',
                fontSize: 12,
                lineHeight: 1.75,
                color: 'var(--console-ink)',
                fontFamily: 'ui-monospace, SFMono-Regular, Menlo, monospace',
                whiteSpace: 'pre-wrap',
                wordBreak: 'break-all',
                margin: 0,
              }}
            >
              {command || '暂时无法生成安装命令，请刷新页面后重试。'}
            </pre>
            <Button
              size="small"
              icon={<Copy />}
              style={{ position: 'absolute', top: 8, right: 8 }}
              onClick={() =>
                copyToClipboard(command)
                  .then(() => message.success('已复制'))
                  .catch(() => message.error('复制失败，请手动选择命令'))
              }
              disabled={!command}
              title="复制安装命令"
              aria-label="复制安装命令"
            />
          </div>
        </div>
      ),
    })

  const installOrUpgradeAgent = () => {
    if (!server?.online) {
      showInstallCmd()
      return
    }
    Modal.confirm({
      title: '同步 Agent？',
      okText: '开始同步',
      onOk: async () => {
        const targetSID = sid
        if (currentSIDRef.current !== targetSID) return
        setBusy('agent')
        try {
          const result = await updateAgent(targetSID)
          if (currentSIDRef.current !== targetSID) return
          if (result.updated === false) {
            message.info(result.output || 'Agent 已是目标版本')
            return
          }
          message.success('Agent 已接收同步，正在重启并重新连接')
          scheduleLoad(4000)
        } catch (e) {
          if (currentSIDRef.current !== targetSID) return
          const text = errMsg(e)
          Modal.error({
            title: 'Agent 同步失败',
            width: MODAL_MD,
            content: (
              <Typography.Paragraph copyable={{ text }} style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-all' }}>
                {text}
              </Typography.Paragraph>
            ),
          })
        } finally {
          if (currentSIDRef.current === targetSID) setBusy('')
        }
      },
    })
  }

  const confirmUninstallAgent = () =>
    Modal.confirm({
      title: '卸载被控端 Agent？',
      okText: '确认卸载 Agent',
      okType: 'danger',
      content: '面板中的配置会保留。',
      onOk: async () => {
        const targetSID = sid
        if (currentSIDRef.current !== targetSID) return
        try {
          await uninstallAgent(targetSID)
          if (currentSIDRef.current !== targetSID) return
          message.success('Agent 正在卸载；面板节点和 sing-box 已保留')
          scheduleLoad(6000)
        } catch (e) {
          if (currentSIDRef.current !== targetSID) return
          throw e
        }
      },
    })

  const confirmUninstallSingbox = () =>
    Modal.confirm({
      title: '卸载 sing-box？',
      okText: '确认卸载 sing-box',
      okType: 'danger',
      content: '配置目录和面板数据会保留。',
      onOk: async () => {
        const targetSID = sid
        if (currentSIDRef.current !== targetSID) return
        setBusy('uninstall-singbox')
        try {
          await uninstallSingbox(targetSID)
          if (currentSIDRef.current !== targetSID) return
          setServer((current) => current ? {
            ...current,
            singbox_installed: false,
            singbox_active: false,
            singbox_version: '',
            singbox_uptime: 0,
          } : current)
          message.success('sing-box 已卸载，配置和面板数据已保留')
        } catch (e) {
          if (currentSIDRef.current !== targetSID) return
          throw e
        } finally {
          if (currentSIDRef.current === targetSID) setBusy('')
        }
      },
    })

  const confirmRestartSingbox = () =>
    Modal.confirm({
      title: '重启 sing-box？',
      content: '正在传输的连接会短暂中断。',
      okText: '确认重启',
      cancelText: '取消',
      onOk: async () => {
        const targetSID = sid
        if (currentSIDRef.current !== targetSID) return
        setBusy('restart')
        try {
          await serviceAction(targetSID, 'restart')
          if (currentSIDRef.current !== targetSID) return
          message.success('sing-box 已重启')
          void load().catch(() => {})
        } catch (e) {
          if (currentSIDRef.current !== targetSID) return
          throw e
        } finally {
          if (currentSIDRef.current === targetSID) setBusy('')
        }
      },
    })

  const onDeleteInbound = (ib: Inbound) => {
    const targetSID = sid
    return Modal.confirm({
      title: '删除入站',
      content: `确认删除「${ib.tag}」？`,
      okType: 'danger',
      okText: '删除',
      cancelText: '取消',
      // Close the confirm immediately; the delete runs in the background behind
      // the "配置下发中" toast, matching the create/update flow.
      onOk: () => {
        if (currentSIDRef.current !== targetSID) return
        applyWithToast(`inbound-del-${ib.id}`, () => deleteInbound(targetSID, ib.id)).then(loadCurrentServer)
      },
    })
  }

  const onToggleInbound = async (inbound: Inbound, enabled: boolean) => {
    const targetSID = sid
    if (currentSIDRef.current !== targetSID || busy || pageLoading) return
    const key = `inbound-toggle-${inbound.id}`
    setBusy(key)
    try {
      const saved = await applyWithToast(key, async () => {
        const result = await updateInbound(targetSID, inbound.id, { enabled })
        if (currentSIDRef.current === targetSID) {
          setServer((previous) => previous?.id === targetSID ? {
            ...previous,
            inbounds: previous.inbounds?.map((item) => item.id === inbound.id ? result.inbound : item),
            config_dirty: result.config_dirty ?? previous.config_dirty,
          } : previous)
        }
        return result
      }, '正在保存')
      if (saved) loadCurrentServer()
    } finally {
      if (currentSIDRef.current === targetSID) setBusy((current) => current === key ? '' : current)
    }
  }

  const onDeleteOutbound = (o: Outbound) => {
    const targetSID = sid
    return Modal.confirm({
      title: '删除出站',
      content: `确认删除「${o.tag}」？`,
      okType: 'danger',
      okText: '删除',
      cancelText: '取消',
      onOk: () => {
        if (currentSIDRef.current !== targetSID) return
        applyWithToast(`outbound-del-${o.id}`, () => deleteOutbound(targetSID, o.id)).then(loadCurrentServer)
      },
    })
  }

  const onToggleRule = async (r: RouteRule, enabled: boolean) => {
    const targetSID = sid
    const key = `rule-toggle-${r.id}`
    if (currentSIDRef.current !== targetSID || busy === key) return
    setBusy(key)
    try {
      const saved = await applyWithToast(key, () =>
        updateRule(targetSID, r.id, {
          match: r.match || {},
          outbound: r.outbound,
          enabled,
          remark: r.remark,
          sort: r.sort,
        }),
      )
      if (saved && currentSIDRef.current === targetSID) void loadCurrentServer()
    } finally {
      if (currentSIDRef.current === targetSID) setBusy('')
    }
  }

  const onDeleteRule = (r: RouteRule) => {
    const targetSID = sid
    return Modal.confirm({
      title: '删除路由规则',
      content: '确认删除该路由规则？',
      okType: 'danger',
      okText: '删除',
      cancelText: '取消',
      onOk: () => {
        if (currentSIDRef.current !== targetSID) return
        applyWithToast(`rule-del-${r.id}`, () => deleteRule(targetSID, r.id)).then(loadCurrentServer)
      },
    })
  }

  const run = async (label: string, fn: () => Promise<unknown>, ok = '操作完成') => {
    const targetSID = sid
    if (currentSIDRef.current !== targetSID) return
    setBusy(label)
    try {
      const result = await fn()
      if (currentSIDRef.current !== targetSID) return
      if (isConfigApplyResult(result)) showConfigApplyResult(result)
      else message.success(ok)
      void load().catch(() => {})
    } catch (e) {
      if (currentSIDRef.current === targetSID) message.error(errMsg(e))
    } finally {
      if (currentSIDRef.current === targetSID) setBusy('')
    }
  }

  const doInstall = async () => {
    const v = await installForm.validateFields()
    setInstallOpen(false)
    run('install', async () => {
      const started = await startSingboxInstallJob({
        server_ids: [sid],
        channel: v.channel || 'stable',
        version: v.version || '',
        method: 'script',
      })
      const finished = await waitForSingboxInstallJob(started)
      const result = finished.results[0]
      if (!result || !result.success) {
        throw new Error(result?.error || 'sing-box 更新失败')
      }
      Modal.info({ title: '安装输出', width: MODAL_MD, content: <pre style={{ whiteSpace: 'pre-wrap' }}>{result.output || 'ok'}</pre> })
    }, '安装完成')
  }

  const openConfigEditor = async () => {
    const targetSID = sid
    if (currentSIDRef.current !== targetSID) return
    invalidateConfigEditor()
    const controller = new AbortController()
    const session = { serverID: targetSID, request: controller as AbortController | null, saving: false }
    cfgSessionRef.current = session
    const isCurrentSession = () => cfgSessionRef.current === session && currentSIDRef.current === targetSID
    // Each opening gets a new Modal instance, including its internal submit lock.
    setCfgSessionID((value) => value + 1)
    setCfgOpen(true)
    setCfgLoading(true)
    setCfgSaving(false)
    setCfgText('')
    setCfgPreview(true)
    try {
      const cfg = await remoteConfig(targetSID, controller.signal)
      if (!isCurrentSession()) return
      setCfgPreview(cfg.source === 'panel')
      let text = cfg.raw || ''
      try {
        text = JSON.stringify(JSON.parse(text), null, 2)
      } catch {
        // leave raw text as-is if it isn't valid JSON
      }
      setCfgText(cfg.exists ? text : '')
    } catch (e) {
      if (isCurrentSession() && !isCanceledRequest(e)) message.error(errMsg(e))
    } finally {
      if (isCurrentSession()) {
        session.request = null
        setCfgLoading(false)
      }
    }
  }

  const saveConfig = async () => {
    const session = cfgSessionRef.current
    if (!session || session.saving || session.request || cfgPreview) return
    const targetSID = session.serverID
    if (targetSID !== sid || currentSIDRef.current !== targetSID) {
      message.error('服务器已切换，请重新打开配置编辑器')
      closeConfigEditor()
      return
    }
    const isCurrentSession = () => cfgSessionRef.current === session && currentSIDRef.current === targetSID
    session.saving = true
    setCfgSaving(true)
    try {
      const result = await applyRawConfig(targetSID, cfgText)
      if (!isCurrentSession()) return
      if (result.summary.skipped?.length) {
        const preview = result.summary.skipped.slice(0, 2).join('；')
        const more = result.summary.skipped.length > 2 ? ` 等 ${result.summary.skipped.length} 项` : ''
        message.warning({
          content: `已下发并同步；${result.summary.skipped.length} 项无法转换为面板表单，已在原始配置中完整保留：${preview}${more}`,
          duration: 8,
        })
      } else {
        message.success('已校验、下发并自动进入面板管理')
      }
      for (const warning of result.warnings ?? []) {
        message.warning({ content: `安全提醒：${warning}`, duration: 10 })
      }
      closeConfigEditor()
      void load().catch(() => {})
    } catch (e) {
      if (isCurrentSession()) message.error(errMsg(e))
    } finally {
      if (isCurrentSession()) {
        session.saving = false
        setCfgSaving(false)
      }
    }
  }

  const resetOverlay = async () => {
    const session = cfgSessionRef.current
    if (!session || session.saving || session.request || cfgResetting) return
    const targetSID = session.serverID
    if (targetSID !== sid || currentSIDRef.current !== targetSID) {
      message.error('服务器已切换，请重新打开配置编辑器')
      closeConfigEditor()
      return
    }
    const isCurrentSession = () => cfgSessionRef.current === session && currentSIDRef.current === targetSID
    session.saving = true
    setCfgResetting(true)
    try {
      const result = await resetConfigOverlay(targetSID)
      if (!isCurrentSession()) return
      setServer((prev) => (prev && prev.id === targetSID ? {
        ...prev,
        has_config_overlay: false,
        config_dirty: result.config_dirty ?? prev.config_dirty,
      } : prev))
      if (result.apply_state === 'failed' && result.apply_error) {
        message.error(`已重置为面板生成配置，但下发失败：${result.apply_error}`)
      } else if (result.apply_state === 'pending') {
        message.success('已重置为面板生成配置，节点上线后将自动应用')
      } else {
        message.success('已重置并应用面板生成配置')
      }
      closeConfigEditor()
      void load().catch(() => {})
    } catch (e) {
      if (isCurrentSession()) message.error(errMsg(e))
    } finally {
      if (isCurrentSession()) {
        session.saving = false
        setCfgResetting(false)
      }
    }
  }

  const loadCurrentServer = () => {
    if (currentSIDRef.current !== sid) return
    void load().catch((error) => {
      if (!isCanceledRequest(error)) message.error(errMsg(error))
    })
  }



  if (!server) {
    return <RequestState loading={pageLoading} error={loadError} hasData={false} onRetry={loadCurrentServer}><span /></RequestState>
  }
  const finalOutbound = server.final_outbound || 'direct'
  const goSection = (key: string) => navigate(key === defaultSection ? `/admin/servers/${sid}` : `/admin/servers/${sid}/${key}`, { replace: true })
  const addButton: Partial<Record<DetailSection, ReactNode>> = {
    inbounds: <Button type="primary" size="small" icon={<Plus />} onClick={() => { setEditing(null); setFormOpen(true) }}>新增入站</Button>,
    outbounds: <Button type="primary" size="small" icon={<Plus />} onClick={() => { setObEditing(null); setObOpen(true) }}>新增出站</Button>,
    rules: <Button type="primary" size="small" icon={<Plus />} onClick={() => { setRuleEditing(null); setRuleOpen(true) }}>新增规则</Button>,
  }
  const rowActions = (onEdit: () => void, onDelete: () => void, label: string) => (
    <span className="ui-row-actions">
      <Button size="small" type="text" icon={<Pencil />} aria-label={`编辑 ${label}`} onClick={onEdit} />
      <Button size="small" type="text" icon={<Trash2 />} aria-label={`删除 ${label}`} onClick={onDelete} />
    </span>
  )

  const inboundTable = screens.md ? (
    <Table
      rowKey="id"
      scroll={{ x: 640 }}
      dataSource={server.inbounds || []}
      locale={{ emptyText: '暂无入站' }}
      rowClassName={(ib: Inbound, index) => inboundReorder.rowClassName(index, ib.enabled === false ? 'is-disabled' : '')}
      onRow={(_, index) => inboundReorder.onRow(index!)}
      columns={[
        {
          title: '',
          width: 44,
          render: (_, ib: Inbound, index) => (
            <button {...inboundReorder.dragHandleProps(index, `调整入站 ${ib.tag} 顺序`, 'table-sort-help')}>
              <ChevronsUpDown />
            </button>
          ),
        },
        { title: '标签', dataIndex: 'tag', render: (v: string) => <span className="sd-strong">{v}</span> },
        { title: '协议', dataIndex: 'type', render: (v: string) => <ProtocolTag type={v} /> },
        {
          title: '端口',
          dataIndex: 'listen_port',
          render: (v: number, ib: Inbound) => {
            const clientPort = ib.settings?.client_port
            if (clientPort && clientPort > 0 && clientPort !== v) {
              return (
                <Tooltip title={`连接端口 ${clientPort} / 监听端口 ${v}`}>
                  <span className="mono">
                    {clientPort}
                    <span className="faint"> / </span>
                    <span className="muted">{v}</span>
                  </span>
                </Tooltip>
              )
            }
            return v > 0 ? <span className="mono">{v}</span> : <span className="faint">—</span>
          },
        },
        { title: '用户', render: (_, ib: Inbound) => <span className="muted">{ib.settings?.multi_user ? '多用户' : '单用户'}</span> },
        {
          title: '启用',
          dataIndex: 'enabled',
          width: 72,
          render: (enabled: boolean, ib: Inbound) => (
            <Switch
              size="small"
              checked={enabled !== false}
              disabled={!!busy || pageLoading}
              aria-label={`启用入站 ${ib.tag}`}
              onChange={(checked) => void onToggleInbound(ib, checked)}
            />
          ),
        },
        { title: '', width: 88, align: 'right', render: (_, ib: Inbound) => rowActions(() => { setEditing(ib); setFormOpen(true) }, () => onDeleteInbound(ib), `入站 ${ib.tag}`) },
      ]}
    />
  ) : (
    <div className="ui-card sd-m-list">
      {(server.inbounds || []).length === 0 ? <div className="ui-empty">暂无入站</div> : (server.inbounds || []).map((ib) => (
        <div key={ib.id} className={`sd-m-row${ib.enabled === false ? ' is-disabled' : ''}`}>
          <div className="sd-m-head">
            <span className="sd-strong">{ib.tag}</span>
            <ProtocolTag type={ib.type} />
            <div className="sd-m-actions">
              <Switch
                size="small"
                checked={ib.enabled !== false}
                disabled={!!busy || pageLoading}
                aria-label={`启用入站 ${ib.tag}`}
                onChange={(checked) => void onToggleInbound(ib, checked)}
              />
              {rowActions(() => { setEditing(ib); setFormOpen(true) }, () => onDeleteInbound(ib), `入站 ${ib.tag}`)}
            </div>
          </div>
          <div className="sd-m-meta">
            <span className="mono">{ib.settings?.client_port && ib.settings.client_port !== ib.listen_port ? `${ib.settings.client_port} / ${ib.listen_port}` : (ib.listen_port > 0 ? `:${ib.listen_port}` : '—')}</span>
            <span>{ib.settings?.multi_user ? '多用户' : '单用户'}</span>
          </div>
        </div>
      ))}
    </div>
  )

  const outboundTable = screens.md ? (
    <Table
      rowKey="id"
      tableLayout="fixed"
      scroll={{ x: 680 }}
      dataSource={outbounds}
      locale={{ emptyText: '暂无出站' }}
      rowClassName={(_, index) => outboundReorder.rowClassName(index)}
      onRow={(_, index) => outboundReorder.onRow(index!)}
      columns={[
        {
          title: '',
          width: 44,
          render: (_, o: Outbound, index) => (
            <button {...outboundReorder.dragHandleProps(index, `调整出站 ${o.tag} 顺序`, 'table-sort-help')}>
              <ChevronsUpDown />
            </button>
          ),
        },
        { title: '标签', dataIndex: 'tag', width: 140, ellipsis: true, render: (v: string) => <span className="sd-strong">{v}</span> },
        { title: '类型', dataIndex: 'type', width: 112, render: (v: string) => <ProtocolTag type={v} /> },
        { title: '地址', ellipsis: true, render: (_, o: Outbound) => <span className="mono">{formatHostPort(o.settings?.server, o.settings?.server_port, '—')}</span> },
        {
          title: '连通性',
          width: 136,
          render: (_, o: Outbound) => {
            const t = obTests[o.id]
            const isTesting = testing.has(o.id)
            return (
              <span className="sd-test">
                <span className="sd-test-result">
                  {isTesting
                    ? <span className="faint">测试中…</span>
                    : !t
                      ? <span className="faint">—</span>
                      : t.ok
                        ? <Status tone="ok">{t.latency_ms} ms</Status>
                        : t.inconclusive
                          ? <StatusDetail tone="warn" label="仅解析" detail={t.note} />
                          : <StatusDetail tone="error" label="不通" detail={t.error} />}
                </span>
                <Button size="small" type="text" icon={<RotateCw />} loading={isTesting} onClick={() => void runTest(o)} aria-label={`测试 ${o.tag} 连通性`} />
              </span>
            )
          },
        },
        { title: '', width: 88, align: 'right', render: (_, o: Outbound) => rowActions(() => { setObEditing(o); setObOpen(true) }, () => onDeleteOutbound(o), `出站 ${o.tag}`) },
      ]}
    />
  ) : (
    <div className="ui-card sd-m-list">
      {outbounds.length === 0 ? <div className="ui-empty">暂无出站</div> : outbounds.map((o) => {
        const t = obTests[o.id]
        const isTesting = testing.has(o.id)
        return (
          <div key={o.id} className="sd-m-row">
            <div className="sd-m-head">
              <span className="sd-strong">{o.tag}</span>
              <ProtocolTag type={o.type} />
              <div className="sd-m-actions">
                <Button size="small" type="text" icon={<RotateCw />} loading={isTesting} onClick={() => void runTest(o)} aria-label={`测试 ${o.tag} 连通性`} />
                {rowActions(() => { setObEditing(o); setObOpen(true) }, () => onDeleteOutbound(o), `出站 ${o.tag}`)}
              </div>
            </div>
            <div className="sd-m-meta">
              <span className="mono sd-m-addr">{formatHostPort(o.settings?.server, o.settings?.server_port, '—')}</span>
              {isTesting
                ? <span className="faint">测试中…</span>
                : t
                  ? (t.ok ? <Status tone="ok">{t.latency_ms} ms</Status> : t.inconclusive ? <StatusDetail tone="warn" label="仅解析" detail={t.note} /> : <StatusDetail tone="error" label="不通" detail={t.error} />)
                  : null}
            </div>
          </div>
        )
      })}
    </div>
  )

  const userLabelByAuth = new Map(routeUsers.map((u) => [u.auth_user, u.name]))
  const userIdByAuth = new Map(routeUsers.map((u) => [u.auth_user, u.id]))
  const matchChips = (r: RouteRule) => {
    const m = r.match || {}
    const authUsers = m.auth_user?.map((v) => userLabelByAuth.get(v) || v)
    const singleAuthUserId = m.auth_user?.length === 1 ? userIdByAuth.get(m.auth_user[0]) : undefined
    const networkValues = Array.isArray(m.network)
      ? m.network.map((v) => String(v).toUpperCase())
      : (m.network ? [String(m.network).toUpperCase()] : undefined)
    const groups: [string, (string | number)[] | undefined, string | undefined][] = [
      [m.rule_set_ip_cidr_match_source ? '来源规则集' : '规则集', m.rule_set, '/admin/rules'],
      ['入站', m.inbound, `/admin/servers/${sid}/inbounds`],
      ['域名', m.domain, undefined], ['后缀', m.domain_suffix, undefined],
      ['用户', authUsers, singleAuthUserId ? `/admin/users/${singleAuthUserId}` : undefined],
      ['关键词', m.domain_keyword, undefined], ['正则', m.domain_regex, undefined], ['目标 IP', m.ip_cidr, undefined], ['来源 IP', m.source_ip_cidr, undefined],
      ['端口', m.port, undefined], ['端口范围', m.port_range, undefined], ['源端口', m.source_port, undefined], ['源端口范围', m.source_port_range, undefined],
      ['协议', m.protocol, undefined], ['客户端', m.client, undefined], ['网络', networkValues, undefined],
      ['进程名', m.process_name, undefined], ['进程路径', m.process_path, undefined], ['包名', m.package_name, undefined],
      ['Clash', m.clash_mode ? [m.clash_mode] : undefined, undefined],
      ['DNS', m.server ? [String(m.server)] : undefined, undefined],
      ['解析策略', m.strategy ? [String(m.strategy)] : undefined, undefined],
      ['覆盖目标', m.override_address ? [`${m.override_address}${m.override_port ? `:${m.override_port}` : ''}`] : (m.override_port ? [`:${m.override_port}`] : undefined), undefined],
    ]
    const chips = groups.flatMap(([label, values, to]) => {
      const items = (values || []).map(String).filter(Boolean)
      if (!items.length) return []
      const preview = items.length > 3 ? `${items.slice(0, 3).join(', ')} +${items.length - 3}` : items.join(', ')
      if (to) {
        return [<Link key={label} className="sd-chip" to={to} title={items.join(', ')}><span>{label}</span>{preview}</Link>]
      }
      return [<span key={label} className="sd-chip" title={items.join(', ')}><span>{label}</span>{preview}</span>]
    })
    if (m.ip_is_private) chips.push(<span key="ip_is_private" className="sd-chip"><span>目标</span>内网 IP</span>)
    if (m.source_ip_is_private) chips.push(<span key="source_ip_is_private" className="sd-chip"><span>来源</span>内网 IP</span>)
    if (m.invert) chips.push(<span key="invert" className="sd-chip"><span>逻辑</span>取反</span>)
    const handledKeys = new Set([
      'action', 'method', 'sniffer', 'rule_set', 'rule_set_ip_cidr_match_source', 'inbound', 'domain', 'domain_suffix',
      'auth_user', 'domain_keyword', 'domain_regex', 'ip_cidr', 'source_ip_cidr', 'port', 'port_range',
      'source_port', 'source_port_range', 'protocol', 'client', 'network', 'process_name', 'process_path',
      'package_name', 'clash_mode', 'server', 'strategy', 'override_address', 'override_port', 'ip_is_private', 'source_ip_is_private', 'invert',
    ])
    for (const [k, v] of Object.entries(m)) {
      if (handledKeys.has(k) || v === undefined || v === null || v === false || v === '') continue
      if (Array.isArray(v) && v.length === 0) continue
      if (typeof v === 'object' && !Array.isArray(v) && Object.keys(v as Record<string, unknown>).length === 0) continue
      const formatted = Array.isArray(v) ? v.map(String).join(', ') : (typeof v === 'object' ? JSON.stringify(v) : String(v))
      chips.push(<span key={`extra-${k}`} className="sd-chip"><span>{k}</span>{formatted}</span>)
    }
    return chips.length ? chips : [<span key="all" className="faint">全部流量</span>]
  }
  const ruleTarget = (r: RouteRule) => {
    const v = r.outbound
    const act = (r.match?.action as string) || (v === 'block' ? 'reject' : v)
    if (act === 'reject' || v === 'block' || v === 'reject') {
      const rejectLabel = r.match?.method === 'drop' ? '静默丢弃' : r.match?.method === 'reply' ? 'ICMP 回复' : '快速拒绝'
      return <span className="sd-rule-target"><span className="sd-rule-verb">拒绝</span><span>{rejectLabel}</span></span>
    }
    if (act === 'sniff' || v === 'sniff') return '协议嗅探'
    if (act === 'hijack-dns' || v === 'hijack-dns') return 'DNS 劫持'
    if (act === 'resolve' || v === 'resolve') return 'DNS 解析'
    if (act === 'route-options' || v === 'route-options') return '路由选项'
    return (
      <span className="sd-rule-target">
        <span className="sd-rule-verb">转发</span>
        {v && v !== 'direct'
          ? <Link className="mono entity-link" to={`/admin/servers/${sid}/outbounds`}>{v}</Link>
          : <span className="mono">{v}</span>}
      </span>
    )
  }

  const ruleLabel = (r: RouteRule, index: number) => r.remark?.trim() || `第 ${index + 1} 条规则`

  const rulesTable = (
    <>
      {routeUsersError && (
        <Alert
          className="mb-3"
          type="warning"
          showIcon
          message={`可选路由用户加载失败：${routeUsersError}`}
          action={<Button size="small" type="text" onClick={loadRouteUsers}>重试</Button>}
        />
      )}
      {screens.md ? (
        <Table
          rowKey="id"
          scroll={{ x: 640 }}
          dataSource={rules}
          locale={{ emptyText: '暂无规则' }}
          rowClassName={(r: RouteRule, index) => ruleReorder.rowClassName(index, r.enabled ? '' : 'is-disabled')}
          onRow={(_, index) => ruleReorder.onRow(index!)}
          columns={[
            {
              title: '',
              width: 72,
              render: (_, __, index) => (
                <span className="sd-rule-order">
                  <button {...ruleReorder.dragHandleProps(index, `调整第 ${index + 1} 条规则顺序`, 'rule-sort-help')}>
                    <ChevronsUpDown />
                  </button>
                  <span className="sd-rule-idx">#{index + 1}</span>
                </span>
              ),
            },
            { title: '匹配', render: (_, r: RouteRule) => <span className="sd-chips">{matchChips(r)}</span> },
            { title: '执行', width: 176, render: (_, r: RouteRule) => ruleTarget(r) },
            {
              title: '启用',
              dataIndex: 'enabled',
              width: 72,
              render: (v: boolean, r: RouteRule, index: number) => (
                <Switch
                  size="small"
                  checked={v}
                  disabled={busy === `rule-toggle-${r.id}`}
                  aria-label={`启用 ${ruleLabel(r, index)}`}
                  onChange={(checked) => void onToggleRule(r, checked)}
                />
              ),
            },
            { title: '', width: 88, align: 'right', render: (_, r: RouteRule, index: number) => rowActions(() => { setRuleEditing(r); setRuleOpen(true) }, () => onDeleteRule(r), ruleLabel(r, index)) },
          ]}
        />
      ) : (
        <div className="ui-card sd-m-list">
          {rules.length === 0 ? <div className="ui-empty">暂无规则</div> : rules.map((r, index) => (
            <div key={r.id} className={`sd-m-row${r.enabled ? '' : ' is-disabled'}`}>
              <div className="sd-m-head">
                <span className="sd-rule-idx">#{index + 1}</span>
                {ruleTarget(r)}
                <div className="sd-m-actions">
                  <Switch
                    size="small"
                    checked={r.enabled}
                    disabled={busy === `rule-toggle-${r.id}`}
                    aria-label={`启用 ${ruleLabel(r, index)}`}
                    onChange={(checked) => void onToggleRule(r, checked)}
                  />
                  {rowActions(() => { setRuleEditing(r); setRuleOpen(true) }, () => onDeleteRule(r), ruleLabel(r, index))}
                </div>
              </div>
              <div className="sd-chips">{matchChips(r)}</div>
            </div>
          ))}
        </div>
      )}
      <div className="sd-final">
        <span>其余流量（兜底）</span>
        <Select
          size="small"
          aria-label="兜底出站"
          value={finalOutbound}
          disabled={busy === 'final'}
          loading={busy === 'final'}
          popupMatchSelectWidth={false}
          onChange={(v) => { if (v !== finalOutbound) void onSetFinal(v) }}
          options={[...new Set(['direct', finalOutbound, ...outboundTags])].map((tag) => ({ value: tag, label: tag }))}
        />
      </div>
    </>
  )

  const views: Record<DetailSection, ReactNode> = {
    inbounds: inboundTable,
    outbounds: outboundTable,
    rules: rulesTable,
    host: (
      <ServerHost
        key={`host-${sid}`}
        server={server}
        busy={busy}
        toolbar={tabToolbar}
        onServerPatch={(patch) => setServer((prev) => (prev ? { ...prev, ...patch } : prev))}
        onInstallSingbox={() => setInstallOpen(true)}
        onRestartSingbox={confirmRestartSingbox}
        onInstallAgent={installOrUpgradeAgent}
      />
    ),
    traffic: (
      <ServerTraffic
        key={`traffic-${sid}`}
        onStatus={onSSEMessage}
        serverId={sid}
        toolbar={tabToolbar}
      />
    ),
    logs: (
      <Logs
        key={`logs-${sid}`}
        serverId={sid}
        serverOnline={server?.online}
        serverLogLevel={server?.log_level}
        onLogLevelChange={(level) => setServer((prev) => (prev ? { ...prev, log_level: level } : prev))}
        embedded
        toolbar={tabToolbar}
      />
    ),
  }

  return (
    <RequestState loading={pageLoading} error={loadError || sectionError} hasData onRetry={loadCurrentServer}>
    <div className="sd-page">
      <div className="sd-toolbar">
        <Pills
          label="服务器"
          active={section}
          onChange={goSection}
          actions={undefined}
          items={hostMonitorEnabled ? [
            { key: 'host', label: '概览' },
            { key: 'inbounds', label: '入站', count: server.inbounds?.length || 0 },
            { key: 'outbounds', label: '出站', count: outbounds.length },
            { key: 'rules', label: '路由', count: rules.length },
            { key: 'logs', label: '日志' },
          ] : [
            { key: 'inbounds', label: '入站', count: server.inbounds?.length || 0 },
            { key: 'outbounds', label: '出站', count: outbounds.length },
            { key: 'rules', label: '路由', count: rules.length },
            { key: 'traffic', label: '流量' },
            { key: 'logs', label: '日志' },
          ]}
        />
        <div className="sd-tab-actions" ref={setTabToolbar} />
        <div className="sd-toolbar-actions">
          {section !== 'host' && section !== 'traffic' && section !== 'logs' && <>
            {server.config_dirty && (
              <Button
                className="sd-apply-btn"
                type="primary"
                size="small"
                loading={busy === 'apply-config'}
                disabled={pageLoading || (!!busy && busy !== 'apply-config')}
                onClick={() => void onApplyConfig()}
              >
                应用配置
              </Button>
            )}
            {addButton[section]}
            <ServerOverviewCard
              server={server}
              busy={busy}
              onInstallSingbox={() => setInstallOpen(true)}
              onUninstallSingbox={confirmUninstallSingbox}
              onInstallAgent={installOrUpgradeAgent}
              onUninstallAgent={confirmUninstallAgent}
              onImport={openImport}
              onEditConfig={openConfigEditor}
              onRestart={confirmRestartSingbox}
              onExport={() => setFmtOpen(true)}
            />
          </>}
        </div>
      </div>

      {views[section]}

      <InboundForm
        key={`inbound-${sid}`}
        serverId={sid}
        ipv6Available={server.ipv6_available === true}
        inbound={editing}
        open={formOpen}
        onClose={() => setFormOpen(false)}
        onSaved={loadCurrentServer}
      />

      <OutboundForm
        key={`outbound-${sid}`}
        serverId={sid}
        outbound={obEditing}
        open={obOpen}
        onClose={() => setObOpen(false)}
        onSaved={loadCurrentServer}
      />

      <RuleForm
        key={`rule-${sid}`}
        serverId={sid}
        rule={ruleEditing}
        outboundTags={outboundTags}
        inboundTags={inboundTags}
        users={routeUsers}
        usersError={routeUsersError}
        onRetryUsers={loadRouteUsers}
        open={ruleOpen}
        onClose={() => setRuleOpen(false)}
        onSaved={loadCurrentServer}
      />

      <ImportPreviewModal
        open={importOpen}
        loading={importing}
        summary={importSum}
        onCancel={() => setImportOpen(false)}
        onConfirm={doImport}
      />

      <ConfigEditorModal
        key={cfgSessionID}
        open={cfgOpen}
        loading={cfgLoading}
        saving={cfgSaving}
        preview={cfgPreview}
        hasOverlay={Boolean(server.has_config_overlay)}
        resetting={cfgResetting}
        text={cfgText}
        onText={setCfgText}
        onCancel={closeConfigEditor}
        onSave={saveConfig}
        onResetOverlay={resetOverlay}
      />

      <InstallSingboxModal
        open={installOpen}
        form={installForm}
        onCancel={() => setInstallOpen(false)}
        onConfirm={doInstall}
      />

      <NodeFormatsExportModal serverId={sid} open={fmtOpen} onCancel={() => setFmtOpen(false)} />

      <span id="table-sort-help" className="sr-only">拖动或使用上方向键、下方向键调整顺序</span>
      <span id="rule-sort-help" className="sr-only">使用上方向键或下方向键调整规则顺序</span>
      <div className="sr-only" aria-live="polite" aria-atomic="true">{sortAnnouncement}</div>
    </div>
    </RequestState>
  )
}
