import { useCallback, useEffect, useRef, useState } from 'react'
import { ArrowLeftRight, Check, Copy, Eye, Pencil, Plus, Trash2, X } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import { Section } from '../../components/PageShell'
import { RequestState } from '../../components/RequestState'
import { Alert } from '../../components/ui/alert'
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '../../components/ui/alert-dialog'
import { Button } from '../../components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '../../components/ui/dialog'
import { Input } from '../../components/ui/input'
import { Label } from '../../components/ui/label'
import { Segmented } from '../../components/ui/segmented'
import { SimpleSelect } from '../../components/ui/simple-select'
import { Switch } from '../../components/ui/switch'
import { Textarea } from '../../components/ui/textarea'
import { message } from '../../components/ui/toast'
import {
  createUserForward, createUserOutbound, deleteUserForward, deleteUserOutbound, errMsg, getMe,
  getUserForwards, getUserInbounds, getUserNodes, getUserOutbounds, importUserOutbound, isCanceledRequest,
  previewUserOutbound, renameUserNode, resetSub,
} from '../../lib/api'
import type { OutboundBody, SubscriptionSyncResult, UserForward, UserInboundOption, UserNode, UserPrivateOutbound } from '../../lib/api'
import { showConfigApplyResult } from '../../lib/configApply'
import { formatHostPort } from '../../lib/nodeAddress'
import { buildOutboundBody } from '../../lib/outboundForm'
import { OUTBOUND_PROTOCOL_TYPES } from '../../lib/protocols'
import { useAuth } from '../../lib/store'
import type { OutboundType } from '../../lib/types'
import { copyToClipboard, SHADOWSOCKS_METHODS } from '../../lib/util'
import { SubscriptionLinks } from './SubscriptionLinks'
import { SubscriptionSyncStatus } from './SubscriptionSyncStatus'
import '../../styles/forms.css'
import '../../styles/settings-user.css'

const userNodeKey = (node: UserNode) => node.id || `${node.type}:${node.name}:${node.server}:${node.port}`

interface ManualOutboundForm {
  tag: string
  type: OutboundType
  server: string
  server_port: string
  uuid: string
  method: string
  ss_psk: string
  username: string
  password: string
  snell_version: number
  snell_obfs_mode: string
  tls_mode: 'none' | 'tls' | 'reality'
  sni: string
  reality_server_name: string
  reality_public_key: string
  tls: boolean
  insecure: boolean
}

const DEFAULT_MANUAL_FORM: ManualOutboundForm = {
  tag: '',
  type: 'snell',
  server: '',
  server_port: '',
  uuid: '',
  method: SHADOWSOCKS_METHODS[0],
  ss_psk: '',
  username: '',
  password: '',
  snell_version: 4,
  snell_obfs_mode: 'none',
  tls_mode: 'none',
  sni: '',
  reality_server_name: '',
  reality_public_key: '',
  tls: false,
  insecure: false,
}

function isSubscriptionURL(raw: string): boolean {
  const trimmed = raw.trim()
  if (!trimmed || /\s/.test(trimmed) || !/^https?:\/\//i.test(trimmed)) return false
  try {
    const parsed = new URL(trimmed)
    return !parsed.username && !parsed.password
  } catch {
    return false
  }
}

function CopyIconButton({ text, label }: { text: string; label: string }) {
  const [copied, setCopied] = useState(false)
  const timerRef = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  useEffect(() => () => { if (timerRef.current) clearTimeout(timerRef.current) }, [])

  const handleCopy = async () => {
    try {
      await copyToClipboard(text)
      setCopied(true)
      if (timerRef.current) clearTimeout(timerRef.current)
      timerRef.current = setTimeout(() => setCopied(false), 1500)
    } catch {
      message.error('复制失败')
    }
  }

  return (
    <Button
      type="button"
      variant="ghost"
      size="icon-xs"
      className="size-6 shrink-0 text-[var(--console-faint)] hover:text-[var(--console-ink)]"
      aria-label={label}
      onClick={() => void handleCopy()}
    >
      {copied ? <Check className="size-3.5 text-[var(--console-success)]" /> : <Copy className="size-3.5" />}
    </Button>
  )
}

function useDashboardRequest<T>(request: (signal: AbortSignal) => Promise<T>, initialData: T, enabled = true) {
  const [data, setData] = useState(initialData)
  const [loading, setLoading] = useState(enabled)
  const [error, setError] = useState<string | null>(null)
  const requestRef = useRef<{ generation: number; controller?: AbortController }>({ generation: 0 })
  const reload = useCallback(() => {
    requestRef.current.controller?.abort()
    const controller = new AbortController()
    const generation = ++requestRef.current.generation
    requestRef.current.controller = controller
    const current = () => generation === requestRef.current.generation && !controller.signal.aborted
    setLoading(true)
    setError(null)
    void request(controller.signal)
      .then((next) => { if (current()) setData(next) })
      .catch((cause) => { if (current() && !isCanceledRequest(cause)) setError(errMsg(cause)) })
      .finally(() => {
        if (!current()) return
        requestRef.current.controller = undefined
        setLoading(false)
      })
  }, [request])
  useEffect(() => {
    if (!enabled) {
      requestRef.current.generation++
      requestRef.current.controller?.abort()
      setLoading(false)
      return
    }
    reload()
    return () => {
      requestRef.current.generation++
      requestRef.current.controller?.abort()
    }
  }, [reload, enabled])
  return { data, setData, loading, error, reload }
}

export default function Dashboard() {
  const setUser = useAuth((s) => s.setUser)
  const me = useDashboardRequest<Awaited<ReturnType<typeof getMe>> | null>(getMe, null)
  const user = me.data?.user
  const forwardingEnabled = !!user?.forwarding_enabled
  const [subUrl, setSubUrl] = useState('')
  const [resetSync, setResetSync] = useState<SubscriptionSyncResult>()
  const nodeRequest = useDashboardRequest<UserNode[]>(getUserNodes, [])
  const outboundRequest = useDashboardRequest<UserPrivateOutbound[]>(getUserOutbounds, [], forwardingEnabled)
  const inboundRequest = useDashboardRequest<UserInboundOption[]>(getUserInbounds, [], forwardingEnabled)
  const forwardRequest = useDashboardRequest<UserForward[]>(getUserForwards, [], forwardingEnabled)
  const nodes = nodeRequest.data
  const outbounds = outboundRequest.data
  const inbounds = inboundRequest.data
  const forwards = forwardRequest.data
  const [selectedNode, setSelectedNode] = useState<UserNode | null>(null)

  // Reset subscription confirmation state
  const [resetOpen, setResetOpen] = useState(false)
  const [resetting, setResetting] = useState(false)
  const [resetError, setResetError] = useState('')

  // Import node dialog state
  const [importOpen, setImportOpen] = useState(false)
  const [importMode, setImportMode] = useState<'link' | 'manual'>('link')
  const [importValue, setImportValue] = useState('')
  const [importTag, setImportTag] = useState('')
  const [manualForm, setManualForm] = useState<ManualOutboundForm>(DEFAULT_MANUAL_FORM)
  const [importErrors, setImportErrors] = useState<Record<string, string>>({})
  const [importing, setImporting] = useState(false)
  const [parsingUri, setParsingUri] = useState(false)
  const [uriPreview, setUriPreview] = useState<OutboundBody | null>(null)
  const [uriParseError, setUriParseError] = useState('')
  const [manualDirty, setManualDirty] = useState(false)

  // Forward dialog state
  const [forwardOpen, setForwardOpen] = useState(false)
  const [forwardTarget, setForwardTarget] = useState<{ server_id: number; inbound_id?: number; inbound_tag: string; label: string } | null>(null)
  const [forwardInboundId, setForwardInboundId] = useState('')
  const [forwardOutboundId, setForwardOutboundId] = useState('')
  const [forwardErrors, setForwardErrors] = useState<{ inbound?: string; outbound?: string }>({})
  const [forwarding, setForwarding] = useState(false)

  // Delete confirmation states
  const [deletingForward, setDeletingForward] = useState<UserForward | null>(null)
  const [deleteForwardError, setDeleteForwardError] = useState('')
  const [actionID, setActionID] = useState<number | null>(null)

  const [deletingOutbound, setDeletingOutbound] = useState<UserPrivateOutbound | null>(null)
  const [deleteOutboundError, setDeleteOutboundError] = useState('')
  const [outboundActionID, setOutboundActionID] = useState<number | null>(null)

  // Inline rename state
  const [renameTarget, setRenameTarget] = useState<{ id: string; name: string; isLanding?: boolean } | null>(null)
  const [renameValue, setRenameValue] = useState('')
  const [renaming, setRenaming] = useState(false)

  const mounted = useRef(false)
  const importLock = useRef(false)
  const forwardLock = useRef(false)
  const uriPreviewAbortRef = useRef<AbortController | null>(null)

  const watchedIsSubscription = isSubscriptionURL(importValue)
  const watchedManualType = manualForm.type
  const watchedManualTlsMode = manualForm.tls_mode
  const watchedManualTls = manualForm.tls
  const watchedSnellVer = manualForm.snell_version

  useEffect(() => () => { uriPreviewAbortRef.current?.abort() }, [])

  const load = () => {
    me.reload()
    nodeRequest.reload()
    if (forwardingEnabled) {
      outboundRequest.reload()
      inboundRequest.reload()
      forwardRequest.reload()
    }
  }
  useEffect(() => {
    mounted.current = true
    return () => { mounted.current = false }
  }, [])
  useEffect(() => {
    if (me.data) {
      setSubUrl(me.data.subscription_url)
      setUser(me.data.user)
    }
  }, [me.data, setUser])

  if (!user) return <RequestState loading={me.loading} error={me.error} hasData={false} onRetry={me.reload}><span /></RequestState>

  const updateManualField = <K extends keyof ManualOutboundForm>(key: K, value: ManualOutboundForm[K]) => {
    setManualForm((prev) => ({ ...prev, [key]: value }))
    setManualDirty(true)
    if (importErrors[key]) {
      setImportErrors((prev) => {
        const next = { ...prev }
        delete next[key]
        return next
      })
    }
  }

  const openResetDialog = () => {
    setResetError('')
    setResetOpen(true)
  }

  const confirmReset = async () => {
    if (resetting) return
    setResetting(true)
    setResetError('')
    try {
      const result = await resetSub()
      if (!mounted.current) return
      setResetOpen(false)
      setSubUrl(result.subscription_url)
      setResetSync(result.sync)
      setSelectedNode(null)
      nodeRequest.setData([])
      load()
      message.success('订阅链接已重置，请更新客户端订阅')
    } catch (cause) {
      if (mounted.current) setResetError(errMsg(cause))
    } finally {
      if (mounted.current) setResetting(false)
    }
  }

  const openImportModal = () => {
    uriPreviewAbortRef.current?.abort()
    setImportValue('')
    setImportTag('')
    setManualForm(DEFAULT_MANUAL_FORM)
    setImportErrors({})
    setImportMode('link')
    setUriPreview(null)
    setUriParseError('')
    setManualDirty(false)
    setImportOpen(true)
  }

  const closeImportModal = () => {
    if (importing) return
    uriPreviewAbortRef.current?.abort()
    setParsingUri(false)
    setImportOpen(false)
  }

  const parseUriPreview = async () => {
    const uri = importValue.trim()
    if (!uri || parsingUri || importing) return
    uriPreviewAbortRef.current?.abort()
    const controller = new AbortController()
    uriPreviewAbortRef.current = controller
    setParsingUri(true)
    setUriParseError('')
    setUriPreview(null)
    try {
      const preview = await previewUserOutbound(uri, controller.signal)
      if (controller.signal.aborted || !mounted.current) return
      setUriPreview(preview)
      setImportTag(preview.tag || '')
    } catch (cause) {
      if (!controller.signal.aborted && mounted.current) setUriParseError(errMsg(cause))
    } finally {
      if (!controller.signal.aborted && mounted.current) setParsingUri(false)
    }
  }

  const validateImport = (): Record<string, string> => {
    const errors: Record<string, string> = {}
    if (importMode === 'manual') {
      if (!manualForm.tag.trim()) errors.tag = '请输入出站标签'
      if (!manualForm.type) errors.type = '请选择协议'
      if (!manualForm.server.trim()) errors.server = '请输入服务器地址'
      const portNum = Number(manualForm.server_port)
      if (!manualForm.server_port.trim() || !Number.isInteger(portNum) || portNum < 1 || portNum > 65535) {
        errors.server_port = '请输入端口'
      }
      if ((watchedManualType === 'vless' || watchedManualType === 'vmess' || watchedManualType === 'tuic') && !manualForm.uuid.trim()) {
        errors.uuid = '请输入 UUID'
      }
      if (watchedManualType === 'shadowsocks') {
        if (!manualForm.method) errors.method = '请选择加密方式'
        if (!manualForm.ss_psk.trim()) errors.ss_psk = '请输入密码'
      }
      if (
        (watchedManualType === 'trojan' || watchedManualType === 'hysteria2' || watchedManualType === 'tuic' || watchedManualType === 'anytls' || watchedManualType === 'snell')
        && !manualForm.password.trim()
      ) {
        errors.password = '请输入密码或 PSK'
      }
      if (watchedManualType === 'vless' && watchedManualTlsMode === 'reality') {
        if (!manualForm.reality_server_name.trim()) errors.reality_server_name = '请输入 REALITY SNI'
        if (!manualForm.reality_public_key.trim()) errors.reality_public_key = '请输入 REALITY 公钥'
      }
    } else {
      if (!importValue.trim()) errors.value = '请输入节点链接或订阅地址'
      if (!watchedIsSubscription && uriPreview && !importTag.trim()) errors.tag = '请输入出站标签'
    }
    return errors
  }

  const submitImport = async () => {
    if (importLock.current) return
    const errors = validateImport()
    if (Object.keys(errors).length > 0) {
      setImportErrors(errors)
      return
    }
    setImportErrors({})
    importLock.current = true
    setImporting(true)
    try {
      if (importMode === 'manual') {
        const built = buildOutboundBody(null, {
          ...manualForm,
          server_port: Number(manualForm.server_port),
        })
        await createUserOutbound({
          tag: manualForm.tag.trim(),
          type: built.type,
          settings: built.settings,
        })
      } else {
        const raw = importValue.trim()
        if (isSubscriptionURL(raw)) {
          await importUserOutbound({ url: raw })
        } else {
          const tag = importTag.trim()
          await importUserOutbound(uriPreview && tag ? { uri: raw, tag } : { uri: raw })
        }
      }
      if (!mounted.current) return
      setImportOpen(false)
      setUriPreview(null)
      setUriParseError('')
      setManualDirty(false)
      setImportValue('')
      setImportTag('')
      setManualForm(DEFAULT_MANUAL_FORM)
      outboundRequest.reload()
      message.success('已添加落地节点')
    } catch (cause) {
      if (mounted.current) message.error(errMsg(cause))
    } finally {
      importLock.current = false
      if (mounted.current) setImporting(false)
    }
  }

  const openForwardModal = (entry?: { server_id: number; inbound_id?: number; inbound_tag: string; label: string }) => {
    setForwardErrors({})
    setForwardOutboundId('')
    if (entry) {
      setForwardTarget(entry)
      setForwardInboundId(entry.inbound_id ? String(entry.inbound_id) : '')
    } else {
      setForwardTarget(null)
      setForwardInboundId('')
    }
    setForwardOpen(true)
  }

  const submitForward = async () => {
    if (forwardLock.current) return
    const errors: { inbound?: string; outbound?: string } = {}
    if (!forwardTarget && !forwardInboundId) errors.inbound = '请选择入口节点'
    if (!forwardOutboundId) errors.outbound = '请选择落地节点'
    if (errors.inbound || errors.outbound) {
      setForwardErrors(errors)
      return
    }
    setForwardErrors({})
    forwardLock.current = true
    setForwarding(true)
    try {
      const inboundNum = Number(forwardInboundId)
      const outboundNum = Number(forwardOutboundId)
      const targetServerID = forwardTarget?.server_id ?? inbounds.find((item) => item.id === inboundNum && item.multi_user)?.server_id
      const targetInboundTag = forwardTarget?.inbound_tag ?? inbounds.find((item) => item.id === inboundNum && item.multi_user)?.tag
      if (!targetServerID || !targetInboundTag || !outbounds.some((item) => item.id === outboundNum)) {
        throw new Error('请选择有效的入口节点和落地节点')
      }
      if (!mounted.current) return
      const result = await createUserForward({
        inbound_server_id: targetServerID,
        inbound_tag: targetInboundTag,
        outbound_id: outboundNum,
      })
      if (!mounted.current) return
      setForwardOpen(false)
      setForwardTarget(null)
      load()
      showConfigApplyResult(result)
    } catch (cause) {
      if (mounted.current) message.error(errMsg(cause))
    } finally {
      forwardLock.current = false
      if (mounted.current) setForwarding(false)
    }
  }

  const confirmDeleteForward = async () => {
    if (!deletingForward || actionID !== null) return
    setActionID(deletingForward.id)
    setDeleteForwardError('')
    try {
      const result = await deleteUserForward(deletingForward.id)
      if (!mounted.current) return
      setDeletingForward(null)
      load()
      showConfigApplyResult(result)
    } catch (cause) {
      if (mounted.current) setDeleteForwardError(errMsg(cause))
    } finally {
      if (mounted.current) setActionID(null)
    }
  }

  const confirmDeleteOutbound = async () => {
    if (!deletingOutbound || outboundActionID !== null) return
    setOutboundActionID(deletingOutbound.id)
    setDeleteOutboundError('')
    try {
      await deleteUserOutbound(deletingOutbound.id)
      if (!mounted.current) return
      setDeletingOutbound(null)
      outboundRequest.reload()
      message.success('已删除落地节点')
    } catch (cause) {
      if (mounted.current) setDeleteOutboundError(errMsg(cause))
    } finally {
      if (mounted.current) setOutboundActionID(null)
    }
  }

  const forwardByID = new Map(forwards.map((f) => [f.id, f]))
  const forwardInboundOptions = inbounds.filter((item) => item.multi_user)
  const forwardableInboundByKey = new Map(forwardInboundOptions.map((item) => [`${item.server_id}:${item.tag}`, item]))

  const resolveForwardEntry = (n: UserNode) => {
    if (!forwardingEnabled) return null
    if (n.kind === 'forward' || n.kind === 'custom') return null
    if (n.forwardable && n.server_id && n.inbound_tag) {
      return { server_id: n.server_id, inbound_id: n.inbound_id, inbound_tag: n.inbound_tag, label: n.name }
    }
    if (n.server_id && n.inbound_tag) {
      const matched = forwardableInboundByKey.get(`${n.server_id}:${n.inbound_tag}`)
      if (matched) return { server_id: matched.server_id, inbound_id: matched.id, inbound_tag: matched.tag, label: n.name }
    }
    return null
  }

  const startInlineRename = (target: { id: string; name: string; isLanding?: boolean }) => {
    setRenameTarget(target)
    setRenameValue(target.name)
  }

  const cancelInlineRename = () => {
    if (renaming) return
    setRenameTarget(null)
    setRenameValue('')
  }

  const submitRename = async () => {
    if (!renameTarget || renaming) return
    const nextName = renameValue.trim()
    if (renameTarget.isLanding && !nextName) {
      message.error('落地节点名称不能为空')
      return
    }
    if (nextName === renameTarget.name) {
      setRenameTarget(null)
      return
    }
    setRenaming(true)
    try {
      await renameUserNode({ id: renameTarget.id, name: nextName })
      if (!mounted.current) return
      setRenameTarget(null)
      setRenameValue('')
      nodeRequest.reload()
      if (forwardingEnabled) {
        outboundRequest.reload()
        forwardRequest.reload()
      }
      message.success('已更新节点名称')
    } catch (cause) {
      if (mounted.current) message.error(errMsg(cause))
    } finally {
      if (mounted.current) setRenaming(false)
    }
  }

  const copyNodeLink = async (link: string) => {
    try {
      await copyToClipboard(link)
      message.success('已复制节点链接')
    } catch {
      message.error('复制失败')
    }
  }

  const landingRows = forwardingEnabled ? outbounds : []
  const hasAnyRows = nodes.length > 0 || landingRows.length > 0
  const listLoading = nodeRequest.loading || (forwardingEnabled && outboundRequest.loading && !hasAnyRows)
  const listError = nodeRequest.error || (forwardingEnabled ? outboundRequest.error : null)
  const importProtected = importing || !!uriPreview || (importMode === 'manual' && manualDirty)

  return (
    <RequestState loading={me.loading} error={me.error} hasData onRetry={me.reload}>
      <div className="sub-page">
        <Section
          title="订阅链接"
          actions={
            <Button variant="outline" size="sm" className="h-7 px-2.5 text-xs" onClick={openResetDialog}>
              重置链接
            </Button>
          }
        >
          <SubscriptionLinks url={subUrl} />
          <SubscriptionSyncStatus key={subUrl} initial={resetSync} />
        </Section>
        <Section
          title="节点列表"
          actions={
            forwardingEnabled ? (
              <Button variant="outline" size="sm" className="h-7 px-2.5 text-xs" onClick={openImportModal}>
                导入节点
              </Button>
            ) : undefined
          }
        >
          <RequestState
            loading={listLoading}
            error={listError}
            hasData={hasAnyRows}
            empty={!listLoading && !listError && !hasAnyRows}
            emptyDescription="暂无节点"
            onRetry={() => { nodeRequest.reload(); if (forwardingEnabled) { outboundRequest.reload(); forwardRequest.reload() } }}
          >
            <div className="ui-card sub-nodes">
              <div className="sub-table-wrap">
                <table className="sub-table">
                  <colgroup>
                    <col style={{ width: '16%' }} />
                    <col style={{ width: '36%' }} />
                    <col style={{ width: '28%' }} />
                    <col style={{ width: '12%' }} />
                    <col style={{ width: '8%' }} />
                  </colgroup>
                  <thead>
                    <tr>
                      <th>协议</th>
                      <th>节点名称</th>
                      <th>服务器地址</th>
                      <th className="is-center">配置</th>
                      <th className="is-center">操作</th>
                    </tr>
                  </thead>
                  <tbody>
                    {nodes.map((n) => {
                      const entry = resolveForwardEntry(n)
                      const linkedForward = n.forward_id ? forwardByID.get(n.forward_id) : undefined
                      return (
                        <tr key={userNodeKey(n)}>
                          <td>
                            <div className="sub-table-proto">
                              <span className="ui-tag">{n.type}</span>
                              {n.outbound_tag && (
                                <span className="sub-table-proto-sub is-chain">{n.outbound_tag}</span>
                              )}
                            </div>
                          </td>
                          <td>
                            <div className="sub-table-name">
                              <span className="sub-table-name-main">
                                {n.id && renameTarget?.id === n.id ? (
                                  <span className="sub-table-rename">
                                    <Input
                                      autoFocus
                                      className="h-7 px-2 py-0.5 text-[13px]"
                                      aria-label={`编辑节点名称 ${n.name}`}
                                      value={renameValue}
                                      disabled={renaming}
                                      placeholder="留空恢复默认名称"
                                      onChange={(e) => setRenameValue(e.target.value)}
                                      onKeyDown={(e) => {
                                        if (e.key === 'Enter') { e.preventDefault(); void submitRename() }
                                        if (e.key === 'Escape') { e.preventDefault(); cancelInlineRename() }
                                      }}
                                    />
                                  </span>
                                ) : (
                                  <button type="button" className="sub-table-name-btn" onClick={() => setSelectedNode(n)}>
                                    <span>{n.name}</span>
                                  </button>
                                )}
                              </span>
                              <span className="sub-table-name-actions">
                                {n.id && renameTarget?.id === n.id ? (
                                  <>
                                    <Button
                                      variant="ghost"
                                      size="icon-xs"
                                      className="size-[22px] text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                                      loading={renaming}
                                      aria-label="保存节点名称"
                                      onClick={() => void submitRename()}
                                    >
                                      {!renaming && <Check className="size-3" />}
                                    </Button>
                                    <Button
                                      variant="ghost"
                                      size="icon-xs"
                                      className="size-[22px] text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                                      disabled={renaming}
                                      aria-label="取消重命名"
                                      onClick={cancelInlineRename}
                                    >
                                      <X className="size-3" />
                                    </Button>
                                  </>
                                ) : (
                                  <>
                                    {n.id && (
                                      <Button
                                        variant="ghost"
                                        size="icon-xs"
                                        className="size-[22px] text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                                        aria-label={`重命名 ${n.name}`}
                                        onClick={() => startInlineRename({ id: n.id!, name: n.name })}
                                      >
                                        <Pencil className="size-3" />
                                      </Button>
                                    )}
                                    {entry && (
                                      <Button
                                        variant="ghost"
                                        size="icon-xs"
                                        className="size-[22px] text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                                        aria-label={`转发 ${n.name}`}
                                        onClick={() => openForwardModal(entry)}
                                      >
                                        <ArrowLeftRight className="size-3" />
                                      </Button>
                                    )}
                                  </>
                                )}
                              </span>
                            </div>
                          </td>
                          <td>
                            <span className="sub-table-addr mono">{formatHostPort(n.server, n.port)}</span>
                          </td>
                          <td className="is-center">
                            <span className="sub-table-ops">
                              <Button
                                variant="ghost"
                                size="icon-sm"
                                className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                                aria-label={`查看配置 ${n.name}`}
                                onClick={() => setSelectedNode(n)}
                              >
                                <Eye className="size-3.5" />
                              </Button>
                              <Button
                                variant="ghost"
                                size="icon-sm"
                                className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                                disabled={!n.link}
                                aria-label={`复制链接 ${n.name}`}
                                onClick={() => { if (n.link) void copyNodeLink(n.link) }}
                              >
                                <Copy className="size-3.5" />
                              </Button>
                            </span>
                          </td>
                          <td className="is-center">
                            <span className="sub-table-ops">
                              {n.kind === 'forward' && n.forward_id && (
                                <Button
                                  variant="ghost"
                                  size="icon-sm"
                                  className="size-7 text-[var(--console-muted)] hover:text-[var(--console-error)]"
                                  loading={actionID === n.forward_id}
                                  aria-label={`删除转发 ${n.name}`}
                                  onClick={() => {
                                    setDeleteForwardError('')
                                    setDeletingForward(linkedForward ?? {
                                      id: n.forward_id!,
                                      server_id: n.server_id || 0,
                                      server_name: '',
                                      inbound_tag: n.inbound_tag || n.name,
                                      outbound_id: 0,
                                      outbound_tag: n.outbound_tag || '',
                                      node_name: n.name,
                                      remark: '',
                                      enabled: true,
                                    })
                                  }}
                                >
                                  {actionID !== n.forward_id && <Trash2 className="size-3.5" />}
                                </Button>
                              )}
                            </span>
                          </td>
                        </tr>
                      )
                    })}
                    {landingRows.map((outbound) => {
                      const detailNode: UserNode = {
                        id: `landing:${outbound.id}`,
                        name: outbound.tag,
                        type: outbound.type,
                        server: outbound.server || '',
                        port: outbound.port || 0,
                        link: outbound.link || '',
                        params: outbound.params || {
                          ...(outbound.server ? { 服务器: outbound.server } : {}),
                          ...(outbound.port ? { 端口: String(outbound.port) } : {}),
                          协议: outbound.type,
                        },
                      }
                      return (
                        <tr key={`landing:${outbound.id}`}>
                          <td>
                            <div className="sub-table-proto">
                              <span className="ui-tag">{outbound.type}</span>
                            </div>
                          </td>
                          <td>
                            <div className="sub-table-name">
                              <span className="sub-table-name-main">
                                {renameTarget?.id === `landing:${outbound.id}` ? (
                                  <span className="sub-table-rename">
                                    <Input
                                      autoFocus
                                      className="h-7 px-2 py-0.5 text-[13px]"
                                      aria-label={`编辑节点名称 ${outbound.tag}`}
                                      value={renameValue}
                                      disabled={renaming}
                                      placeholder="请输入节点名称"
                                      onChange={(e) => setRenameValue(e.target.value)}
                                      onKeyDown={(e) => {
                                        if (e.key === 'Enter') { e.preventDefault(); void submitRename() }
                                        if (e.key === 'Escape') { e.preventDefault(); cancelInlineRename() }
                                      }}
                                    />
                                  </span>
                                ) : (
                                  <>
                                    <button type="button" className="sub-table-name-btn" onClick={() => setSelectedNode(detailNode)}>
                                      <span>{outbound.tag}</span>
                                    </button>
                                    {outbound.remark && <span className="sub-table-proto-sub">{outbound.remark}</span>}
                                  </>
                                )}
                              </span>
                              <span className="sub-table-name-actions">
                                {renameTarget?.id === `landing:${outbound.id}` ? (
                                  <>
                                    <Button
                                      variant="ghost"
                                      size="icon-xs"
                                      className="size-[22px] text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                                      loading={renaming}
                                      aria-label="保存节点名称"
                                      onClick={() => void submitRename()}
                                    >
                                      {!renaming && <Check className="size-3" />}
                                    </Button>
                                    <Button
                                      variant="ghost"
                                      size="icon-xs"
                                      className="size-[22px] text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                                      disabled={renaming}
                                      aria-label="取消重命名"
                                      onClick={cancelInlineRename}
                                    >
                                      <X className="size-3" />
                                    </Button>
                                  </>
                                ) : (
                                  <Button
                                    variant="ghost"
                                    size="icon-xs"
                                    className="size-[22px] text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                                    aria-label={`重命名 ${outbound.tag}`}
                                    onClick={() => startInlineRename({ id: `landing:${outbound.id}`, name: outbound.tag, isLanding: true })}
                                  >
                                    <Pencil className="size-3" />
                                  </Button>
                                )}
                              </span>
                            </div>
                          </td>
                          <td>
                            <span className="sub-table-addr mono">
                              {outbound.server && outbound.port ? formatHostPort(outbound.server, outbound.port) : '—'}
                            </span>
                          </td>
                          <td className="is-center">
                            <span className="sub-table-ops">
                              <Button
                                variant="ghost"
                                size="icon-sm"
                                className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                                aria-label={`查看配置 ${outbound.tag}`}
                                onClick={() => setSelectedNode(detailNode)}
                              >
                                <Eye className="size-3.5" />
                              </Button>
                              <Button
                                variant="ghost"
                                size="icon-sm"
                                className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                                disabled={!outbound.link}
                                aria-label={`复制链接 ${outbound.tag}`}
                                onClick={() => { if (outbound.link) void copyNodeLink(outbound.link) }}
                              >
                                <Copy className="size-3.5" />
                              </Button>
                            </span>
                          </td>
                          <td className="is-center">
                            <span className="sub-table-ops">
                              <Button
                                variant="ghost"
                                size="icon-sm"
                                className="size-7 text-[var(--console-muted)] hover:text-[var(--console-error)]"
                                loading={outboundActionID === outbound.id}
                                aria-label={`删除落地 ${outbound.tag}`}
                                onClick={() => {
                                  setDeleteOutboundError('')
                                  setDeletingOutbound(outbound)
                                }}
                              >
                                {outboundActionID !== outbound.id && <Trash2 className="size-3.5" />}
                              </Button>
                            </span>
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
            </div>
          </RequestState>
        </Section>

        {/* Import Node Dialog */}
        <Dialog open={importOpen} onOpenChange={(open) => { if (!open) closeImportModal() }}>
          <DialogContent
            className="gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[600px]"
            onInteractOutside={(e) => { if (importProtected) e.preventDefault() }}
            onEscapeKeyDown={(e) => { if (importing) e.preventDefault() }}
          >
            <DialogHeader>
              <DialogTitle className="text-[15px] font-semibold">导入节点</DialogTitle>
            </DialogHeader>
            <form
              className="sub-form"
              onSubmit={(e) => {
                e.preventDefault()
                void submitImport()
              }}
            >
              <Segmented<'link' | 'manual'>
                options={[
                  { value: 'link', label: '链接导入' },
                  { value: 'manual', label: '手动配置' },
                ]}
                value={importMode}
                onChange={(mode) => {
                  uriPreviewAbortRef.current?.abort()
                  setParsingUri(false)
                  setUriPreview(null)
                  setUriParseError('')
                  setImportErrors({})
                  setImportMode(mode)
                }}
              />
              {importMode === 'manual' ? (
                <div className="fm-grid gap-y-4 pt-1">
                  <div className="flex flex-col gap-1.5">
                    <Label htmlFor="manual-tag" className="text-[13px] font-normal text-[var(--console-muted)]">出站标签</Label>
                    <Input
                      id="manual-tag"
                      aria-label="出站标签"
                      className="h-[34px]"
                      disabled={importing}
                      value={manualForm.tag}
                      onChange={(e) => updateManualField('tag', e.target.value)}
                    />
                    {importErrors.tag && <p className="text-xs text-[var(--console-error)]">{importErrors.tag}</p>}
                  </div>
                  <div className="flex flex-col gap-1.5">
                    <Label htmlFor="manual-type" className="text-[13px] font-normal text-[var(--console-muted)]">协议</Label>
                    <SimpleSelect
                      id="manual-type"
                      aria-label="协议"
                      disabled={importing}
                      value={manualForm.type}
                      onValueChange={(v) => updateManualField('type', v as OutboundType)}
                      options={OUTBOUND_PROTOCOL_TYPES.map((t) => ({ value: t, label: t }))}
                    />
                    {importErrors.type && <p className="text-xs text-[var(--console-error)]">{importErrors.type}</p>}
                  </div>
                  <div className="flex flex-col gap-1.5">
                    <Label htmlFor="manual-server" className="text-[13px] font-normal text-[var(--console-muted)]">服务器地址</Label>
                    <Input
                      id="manual-server"
                      aria-label="服务器地址"
                      className="mono h-[34px]"
                      disabled={importing}
                      value={manualForm.server}
                      onChange={(e) => updateManualField('server', e.target.value)}
                    />
                    {importErrors.server && <p className="text-xs text-[var(--console-error)]">{importErrors.server}</p>}
                  </div>
                  <div className="flex flex-col gap-1.5">
                    <Label htmlFor="manual-port" className="text-[13px] font-normal text-[var(--console-muted)]">端口</Label>
                    <Input
                      id="manual-port"
                      type="number"
                      min={1}
                      max={65535}
                      step={1}
                      aria-label="端口"
                      className="mono h-[34px] w-full"
                      disabled={importing}
                      value={manualForm.server_port}
                      onChange={(e) => updateManualField('server_port', e.target.value)}
                    />
                    {importErrors.server_port && <p className="text-xs text-[var(--console-error)]">{importErrors.server_port}</p>}
                  </div>

                  {(watchedManualType === 'vless' || watchedManualType === 'vmess' || watchedManualType === 'tuic') && (
                    <div className="fm-full flex flex-col gap-1.5">
                      <Label htmlFor="manual-uuid" className="text-[13px] font-normal text-[var(--console-muted)]">UUID</Label>
                      <Input
                        id="manual-uuid"
                        aria-label="UUID"
                        className="mono h-[34px]"
                        disabled={importing}
                        value={manualForm.uuid}
                        onChange={(e) => updateManualField('uuid', e.target.value)}
                      />
                      {importErrors.uuid && <p className="text-xs text-[var(--console-error)]">{importErrors.uuid}</p>}
                    </div>
                  )}

                  {watchedManualType === 'shadowsocks' && (
                    <>
                      <div className="flex flex-col gap-1.5">
                        <Label htmlFor="manual-method" className="text-[13px] font-normal text-[var(--console-muted)]">加密方式</Label>
                        <SimpleSelect
                          id="manual-method"
                          aria-label="加密方式"
                          disabled={importing}
                          value={manualForm.method}
                          onValueChange={(v) => updateManualField('method', v)}
                          options={SHADOWSOCKS_METHODS.map((m) => ({ value: m, label: m }))}
                        />
                        {importErrors.method && <p className="text-xs text-[var(--console-error)]">{importErrors.method}</p>}
                      </div>
                      <div className="flex flex-col gap-1.5">
                        <Label htmlFor="manual-ss-psk" className="text-[13px] font-normal text-[var(--console-muted)]">密码</Label>
                        <Input
                          id="manual-ss-psk"
                          aria-label="密码"
                          className="mono h-[34px]"
                          disabled={importing}
                          value={manualForm.ss_psk}
                          onChange={(e) => updateManualField('ss_psk', e.target.value)}
                        />
                        {importErrors.ss_psk && <p className="text-xs text-[var(--console-error)]">{importErrors.ss_psk}</p>}
                      </div>
                    </>
                  )}

                  {(watchedManualType === 'socks' || watchedManualType === 'http') && (
                    <>
                      <div className="flex flex-col gap-1.5">
                        <Label htmlFor="manual-username" className="text-[13px] font-normal text-[var(--console-muted)]">用户名</Label>
                        <Input
                          id="manual-username"
                          aria-label="用户名"
                          className="h-[34px]"
                          disabled={importing}
                          value={manualForm.username}
                          onChange={(e) => updateManualField('username', e.target.value)}
                        />
                      </div>
                      <div className="flex flex-col gap-1.5">
                        <Label htmlFor="manual-auth-password" className="text-[13px] font-normal text-[var(--console-muted)]">密码</Label>
                        <Input
                          id="manual-auth-password"
                          aria-label="密码"
                          className="h-[34px]"
                          disabled={importing}
                          value={manualForm.password}
                          onChange={(e) => updateManualField('password', e.target.value)}
                        />
                      </div>
                    </>
                  )}

                  {(watchedManualType === 'trojan' || watchedManualType === 'hysteria2' || watchedManualType === 'tuic' || watchedManualType === 'anytls' || watchedManualType === 'snell') && (
                    <div className="fm-full flex flex-col gap-1.5">
                      <Label htmlFor="manual-password" className="text-[13px] font-normal text-[var(--console-muted)]">
                        {watchedManualType === 'snell' ? 'PSK' : '密码'}
                      </Label>
                      <Input
                        id="manual-password"
                        aria-label={watchedManualType === 'snell' ? 'PSK' : '密码'}
                        className="mono h-[34px]"
                        disabled={importing}
                        value={manualForm.password}
                        onChange={(e) => updateManualField('password', e.target.value)}
                      />
                      {importErrors.password && <p className="text-xs text-[var(--console-error)]">{importErrors.password}</p>}
                    </div>
                  )}

                  {watchedManualType === 'snell' && (
                    <>
                      <div className="flex flex-col gap-1.5">
                        <Label htmlFor="manual-snell-ver" className="text-[13px] font-normal text-[var(--console-muted)]">版本</Label>
                        <SimpleSelect
                          id="manual-snell-ver"
                          aria-label="版本"
                          disabled={importing}
                          value={String(manualForm.snell_version)}
                          onValueChange={(v) => updateManualField('snell_version', Number(v))}
                          options={[{ value: '4', label: 'v4' }, { value: '6', label: 'v6' }]}
                        />
                      </div>
                      {watchedSnellVer === 4 && (
                        <div className="flex flex-col gap-1.5">
                          <Label htmlFor="manual-snell-obfs" className="text-[13px] font-normal text-[var(--console-muted)]">混淆</Label>
                          <SimpleSelect
                            id="manual-snell-obfs"
                            aria-label="混淆"
                            disabled={importing}
                            value={manualForm.snell_obfs_mode}
                            onValueChange={(v) => updateManualField('snell_obfs_mode', v)}
                            options={[{ value: 'none', label: '无' }, { value: 'http', label: 'http' }, { value: 'tls', label: 'tls' }]}
                          />
                        </div>
                      )}
                    </>
                  )}

                  {watchedManualType === 'vless' && (
                    <>
                      <div className="flex flex-col gap-1.5">
                        <Label htmlFor="manual-tls-mode" className="text-[13px] font-normal text-[var(--console-muted)]">TLS 模式</Label>
                        <SimpleSelect
                          id="manual-tls-mode"
                          aria-label="TLS 模式"
                          disabled={importing}
                          value={manualForm.tls_mode}
                          onValueChange={(v) => updateManualField('tls_mode', v as 'none' | 'tls' | 'reality')}
                          options={[
                            { value: 'none', label: '不使用 TLS' },
                            { value: 'tls', label: 'TLS' },
                            { value: 'reality', label: 'REALITY' },
                          ]}
                        />
                      </div>
                      {watchedManualTlsMode === 'tls' && (
                        <div className="flex flex-col gap-1.5">
                          <Label htmlFor="manual-vless-sni" className="text-[13px] font-normal text-[var(--console-muted)]">SNI</Label>
                          <Input
                            id="manual-vless-sni"
                            aria-label="SNI"
                            className="mono h-[34px]"
                            disabled={importing}
                            value={manualForm.sni}
                            onChange={(e) => updateManualField('sni', e.target.value)}
                          />
                        </div>
                      )}
                      {watchedManualTlsMode === 'reality' && (
                        <>
                          <div className="flex flex-col gap-1.5">
                            <Label htmlFor="manual-reality-sni" className="text-[13px] font-normal text-[var(--console-muted)]">SNI</Label>
                            <Input
                              id="manual-reality-sni"
                              aria-label="SNI"
                              className="mono h-[34px]"
                              disabled={importing}
                              value={manualForm.reality_server_name}
                              onChange={(e) => updateManualField('reality_server_name', e.target.value)}
                            />
                            {importErrors.reality_server_name && <p className="text-xs text-[var(--console-error)]">{importErrors.reality_server_name}</p>}
                          </div>
                          <div className="fm-full flex flex-col gap-1.5">
                            <Label htmlFor="manual-reality-pk" className="text-[13px] font-normal text-[var(--console-muted)]">公钥</Label>
                            <Input
                              id="manual-reality-pk"
                              aria-label="公钥"
                              className="mono h-[34px]"
                              disabled={importing}
                              value={manualForm.reality_public_key}
                              onChange={(e) => updateManualField('reality_public_key', e.target.value)}
                            />
                            {importErrors.reality_public_key && <p className="text-xs text-[var(--console-error)]">{importErrors.reality_public_key}</p>}
                          </div>
                        </>
                      )}
                    </>
                  )}

                  {(watchedManualType === 'vmess' || watchedManualType === 'trojan' || watchedManualType === 'hysteria2' || watchedManualType === 'tuic' || watchedManualType === 'anytls' || watchedManualType === 'http') && (
                    <>
                      {watchedManualType !== 'trojan' && watchedManualType !== 'hysteria2' && watchedManualType !== 'tuic' && watchedManualType !== 'anytls' && (
                        <div className="fm-full flex items-center justify-between gap-4 py-1">
                          <Label htmlFor="manual-tls" className="text-[13px] font-normal text-[var(--console-muted)]">启用 TLS</Label>
                          <Switch
                            id="manual-tls"
                            disabled={importing}
                            checked={manualForm.tls}
                            onCheckedChange={(checked) => updateManualField('tls', checked)}
                          />
                        </div>
                      )}
                      {(watchedManualType === 'trojan' || watchedManualType === 'hysteria2' || watchedManualType === 'tuic' || watchedManualType === 'anytls' || watchedManualTls) && (
                        <>
                          <div className="flex flex-col gap-1.5">
                            <Label htmlFor="manual-sni" className="text-[13px] font-normal text-[var(--console-muted)]">SNI</Label>
                            <Input
                              id="manual-sni"
                              aria-label="SNI"
                              className="mono h-[34px]"
                              disabled={importing}
                              value={manualForm.sni}
                              onChange={(e) => updateManualField('sni', e.target.value)}
                            />
                          </div>
                          <div className="flex items-center justify-between gap-4 self-end py-2">
                            <Label htmlFor="manual-insecure" className="text-[13px] font-normal text-[var(--console-muted)]">跳过证书校验</Label>
                            <Switch
                              id="manual-insecure"
                              disabled={importing}
                              checked={manualForm.insecure}
                              onCheckedChange={(checked) => updateManualField('insecure', checked)}
                            />
                          </div>
                        </>
                      )}
                    </>
                  )}
                </div>
              ) : (
                <div className="flex flex-col gap-3">
                  <div className="flex flex-col gap-1.5">
                    <Label htmlFor="import-value" className="text-[13px] font-normal text-[var(--console-muted)]">节点或订阅链接</Label>
                    <Textarea
                      id="import-value"
                      rows={3}
                      className="mono min-h-[78px] max-h-[160px] resize-y"
                      disabled={importing}
                      value={importValue}
                      onChange={(e) => {
                        setImportValue(e.target.value)
                        uriPreviewAbortRef.current?.abort()
                        setParsingUri(false)
                        if (uriPreview) {
                          setUriPreview(null)
                          setImportTag('')
                        }
                        if (uriParseError) setUriParseError('')
                        if (importErrors.value) {
                          setImportErrors((prev) => {
                            const next = { ...prev }
                            delete next.value
                            return next
                          })
                        }
                      }}
                    />
                    {importErrors.value && <p className="text-xs text-[var(--console-error)]">{importErrors.value}</p>}
                  </div>
                  {!watchedIsSubscription && (
                    <>
                      <div className="flex items-center gap-2">
                        <Button
                          type="button"
                          variant="outline"
                          size="sm"
                          className="h-7 px-2.5 text-xs"
                          loading={parsingUri}
                          disabled={importing || !importValue.trim()}
                          onClick={() => void parseUriPreview()}
                        >
                          解析链接
                        </Button>
                      </div>
                      {uriParseError && <Alert variant="destructive">{uriParseError}</Alert>}
                      {uriPreview && (
                        <>
                          <section className="fm-import-preview mb-1">
                            <h3>
                              连接详情 <span className="ui-tag">{uriPreview.type}</span>
                            </h3>
                            <dl className="ui-kv">
                              <div><dt>服务器</dt><dd className="mono">{uriPreview.settings?.server}</dd></div>
                              <div><dt>端口</dt><dd className="mono">{uriPreview.settings?.server_port}</dd></div>
                              <div><dt>安全</dt><dd>{uriPreview.settings?.settings?.tls?.reality?.enabled ? 'REALITY' : uriPreview.settings?.settings?.tls?.enabled ? 'TLS' : '未启用 TLS'}</dd></div>
                            </dl>
                          </section>
                          <div className="flex flex-col gap-1.5">
                            <Label htmlFor="import-tag" className="text-[13px] font-normal text-[var(--console-muted)]">出站标签</Label>
                            <Input
                              id="import-tag"
                              aria-label="出站标签"
                              className="h-[34px]"
                              disabled={importing}
                              value={importTag}
                              onChange={(e) => {
                                setImportTag(e.target.value)
                                if (importErrors.tag) {
                                  setImportErrors((prev) => {
                                    const next = { ...prev }
                                    delete next.tag
                                    return next
                                  })
                                }
                              }}
                            />
                            {importErrors.tag && <p className="text-xs text-[var(--console-error)]">{importErrors.tag}</p>}
                          </div>
                        </>
                      )}
                    </>
                  )}
                </div>
              )}
              <DialogFooter>
                <Button type="button" variant="outline" className="h-[34px] px-3.5 text-[13px]" disabled={importing} onClick={closeImportModal}>
                  取消
                </Button>
                <Button type="submit" className="h-[34px] px-3.5 text-[13px]" loading={importing}>
                  {importMode === 'manual' ? '保存' : '导入'}
                </Button>
              </DialogFooter>
            </form>
          </DialogContent>
        </Dialog>

        {/* Forward Dialog */}
        <Dialog
          open={forwardOpen}
          onOpenChange={(open) => {
            if (!open && !forwarding) {
              setForwardOpen(false)
              setForwardTarget(null)
            }
          }}
        >
          <DialogContent className="gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[440px]">
            <DialogHeader>
              <DialogTitle className="text-[15px] font-semibold">链式代理</DialogTitle>
            </DialogHeader>
            {!forwardTarget && (
              <RequestState loading={inboundRequest.loading} error={inboundRequest.error} hasData={inbounds.length > 0} onRetry={inboundRequest.reload}>
                <span />
              </RequestState>
            )}
            <RequestState loading={outboundRequest.loading} error={outboundRequest.error} hasData={outbounds.length > 0} onRetry={outboundRequest.reload}>
              <span />
            </RequestState>
            <form
              className="sub-form"
              onSubmit={(e) => {
                e.preventDefault()
                void submitForward()
              }}
            >
              {!forwardTarget && (
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="forward-inbound" className="text-[13px] font-normal text-[var(--console-muted)]">入口节点</Label>
                  <SimpleSelect
                    id="forward-inbound"
                    aria-label="入口节点"
                    value={forwardInboundId}
                    onValueChange={(v) => {
                      setForwardInboundId(v)
                      if (forwardErrors.inbound) setForwardErrors((prev) => ({ ...prev, inbound: undefined }))
                    }}
                    options={forwardInboundOptions.map((item) => ({ value: String(item.id), label: `${item.server_name} · ${item.tag}` }))}
                    placeholder="选择入口节点"
                    disabled={forwarding || (inboundRequest.loading && !inbounds.length)}
                  />
                  {forwardErrors.inbound && <p className="text-xs text-[var(--console-error)]">{forwardErrors.inbound}</p>}
                </div>
              )}
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="forward-outbound" className="text-[13px] font-normal text-[var(--console-muted)]">落地节点</Label>
                <SimpleSelect
                  id="forward-outbound"
                  aria-label="落地节点"
                  value={forwardOutboundId}
                  onValueChange={(v) => {
                    setForwardOutboundId(v)
                    if (forwardErrors.outbound) setForwardErrors((prev) => ({ ...prev, outbound: undefined }))
                  }}
                  options={outbounds.map((item) => ({ value: String(item.id), label: item.tag }))}
                  placeholder={outbounds.length ? '选择落地节点' : '请先导入落地节点'}
                  disabled={forwarding || (outboundRequest.loading && !outbounds.length)}
                />
                {forwardErrors.outbound && <p className="text-xs text-[var(--console-error)]">{forwardErrors.outbound}</p>}
              </div>
              {outbounds.length === 0 && (
                <div>
                  <Button
                    type="button"
                    variant="outline"
                    size="sm"
                    className="h-7 gap-1 px-2.5 text-xs"
                    onClick={() => { setForwardOpen(false); openImportModal() }}
                  >
                    <Plus className="size-3.5" />
                    导入落地节点
                  </Button>
                </div>
              )}
              <DialogFooter>
                <Button
                  type="button"
                  variant="outline"
                  className="h-[34px] px-3.5 text-[13px]"
                  disabled={forwarding}
                  onClick={() => { setForwardOpen(false); setForwardTarget(null) }}
                >
                  取消
                </Button>
                <Button type="submit" className="h-[34px] px-3.5 text-[13px]" loading={forwarding}>
                  保存
                </Button>
              </DialogFooter>
            </form>
          </DialogContent>
        </Dialog>

        {/* Node Detail Dialog */}
        <Dialog open={!!selectedNode} onOpenChange={(open) => { if (!open) setSelectedNode(null) }}>
          <DialogContent className="gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[600px]">
            <DialogHeader>
              <DialogTitle className="text-[15px] font-semibold">{selectedNode?.name}</DialogTitle>
            </DialogHeader>
            {selectedNode && (
              <div className="sub-detail">
                {selectedNode.link && (
                  <div className="sub-qr">
                    <div className="sub-qr-box"><QRCodeSVG value={selectedNode.link} size={184} /></div>
                    <span className="ui-tag">{selectedNode.type}</span>
                  </div>
                )}
                <div className="ui-card">
                  <dl className="ui-kv sub-params">
                    {Object.entries(selectedNode.params).map(([key, value]) => (
                      <div key={key}>
                        <dt>{key}</dt>
                        <dd>
                          <span className="mono inline-flex items-center gap-1.5 break-all text-[var(--console-ink)]">
                            <span>{value || '—'}</span>
                            {value && <CopyIconButton text={value} label={`复制 ${key}`} />}
                          </span>
                        </dd>
                      </div>
                    ))}
                  </dl>
                </div>
                {selectedNode.link && (
                  <div className="sub-link">
                    <span className="sub-link-text mono">{selectedNode.link}</span>
                    <CopyIconButton text={selectedNode.link} label="复制链接" />
                  </div>
                )}
              </div>
            )}
            <footer className="flex flex-col-reverse gap-2 sm:flex-row sm:justify-end">
              <Button variant="outline" className="h-[34px] px-3.5 text-[13px]" onClick={() => setSelectedNode(null)}>
                关闭
              </Button>
            </footer>
          </DialogContent>
        </Dialog>

        {/* Reset Subscription Confirmation */}
        <AlertDialog open={resetOpen} onOpenChange={(open) => { if (!open && !resetting) { setResetOpen(false); setResetError('') } }}>
          <AlertDialogContent className="rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)]">
            <AlertDialogHeader>
              <AlertDialogTitle className="text-[15px] font-semibold">重置订阅链接？</AlertDialogTitle>
              <AlertDialogDescription className="text-[13px] text-[var(--console-muted)]">
                旧链接将立即失效，并更换你在多用户节点上的连接凭证。旧节点配置在同步后失效；离线节点将在重连后同步，请更新客户端订阅。
              </AlertDialogDescription>
            </AlertDialogHeader>
            {resetError && <Alert variant="destructive">{resetError}</Alert>}
            <AlertDialogFooter>
              <AlertDialogCancel className="h-[34px] px-3.5 text-[13px]" disabled={resetting}>取消</AlertDialogCancel>
              <Button variant="destructive" className="h-[34px] px-3.5 text-[13px]" loading={resetting} onClick={() => void confirmReset()}>
                重置
              </Button>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>

        {/* Delete Forward Confirmation */}
        <AlertDialog
          open={!!deletingForward}
          onOpenChange={(open) => {
            if (!open && actionID === null) {
              setDeletingForward(null)
              setDeleteForwardError('')
            }
          }}
        >
          <AlertDialogContent className="rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)]">
            <AlertDialogHeader>
              <AlertDialogTitle className="text-[15px] font-semibold">删除转发</AlertDialogTitle>
              <AlertDialogDescription className="text-[13px] text-[var(--console-muted)]">
                {deletingForward ? `确认删除「${deletingForward.inbound_tag} → ${deletingForward.outbound_tag}」？` : ''}
              </AlertDialogDescription>
            </AlertDialogHeader>
            {deleteForwardError && <Alert variant="destructive">{deleteForwardError}</Alert>}
            <AlertDialogFooter>
              <AlertDialogCancel className="h-[34px] px-3.5 text-[13px]" disabled={actionID !== null}>取消</AlertDialogCancel>
              <Button
                variant="destructive"
                className="h-[34px] px-3.5 text-[13px]"
                loading={actionID === deletingForward?.id}
                onClick={() => void confirmDeleteForward()}
              >
                删除
              </Button>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>

        {/* Delete Outbound Confirmation */}
        <AlertDialog
          open={!!deletingOutbound}
          onOpenChange={(open) => {
            if (!open && outboundActionID === null) {
              setDeletingOutbound(null)
              setDeleteOutboundError('')
            }
          }}
        >
          <AlertDialogContent className="rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)]">
            <AlertDialogHeader>
              <AlertDialogTitle className="text-[15px] font-semibold">删除落地节点</AlertDialogTitle>
              <AlertDialogDescription className="text-[13px] text-[var(--console-muted)]">
                {deletingOutbound ? `确认删除「${deletingOutbound.tag}」？` : ''}
              </AlertDialogDescription>
            </AlertDialogHeader>
            {deleteOutboundError && <Alert variant="destructive">{deleteOutboundError}</Alert>}
            <AlertDialogFooter>
              <AlertDialogCancel className="h-[34px] px-3.5 text-[13px]" disabled={outboundActionID !== null}>取消</AlertDialogCancel>
              <Button
                variant="destructive"
                className="h-[34px] px-3.5 text-[13px]"
                loading={outboundActionID === deletingOutbound?.id}
                onClick={() => void confirmDeleteOutbound()}
              >
                删除
              </Button>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      </div>
    </RequestState>
  )
}
