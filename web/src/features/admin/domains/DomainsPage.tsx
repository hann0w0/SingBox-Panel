import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { KeyRound, Pencil, Plus, RefreshCw, Trash2 } from 'lucide-react'
import { PageHeader, Status, StatusDetail } from '../../../components/PageShell'
import { RequestState } from '../../../components/RequestState'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '../../../components/ui/alert-dialog'
import { Button } from '../../../components/ui/button'
import { Checkbox } from '../../../components/ui/checkbox'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '../../../components/ui/dialog'
import { Input } from '../../../components/ui/input'
import { Label } from '../../../components/ui/label'
import { SimpleSelect } from '../../../components/ui/simple-select'
import { Switch } from '../../../components/ui/switch'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '../../../components/ui/table'
import { message } from '../../../components/ui/toast'
import { Tooltip, TooltipContent, TooltipTrigger } from '../../../components/ui/tooltip'
import {
  batchCreateDDNSRecords,
  createDDNSProvider,
  deleteDDNSProvider,
  deleteDDNSRecord,
  errMsg,
  isCanceledRequest,
  listDDNSProviders,
  listDDNSRecords,
  listServers,
  syncDDNSRecord,
  testDDNSProviderByID,
  testDDNSProviderPayload,
  updateDDNSProvider,
  updateDDNSRecord,
  type DDNSCredentialsInput,
} from '../../../lib/api'
import type { DDNSProvider, DDNSProviderType, DDNSRecord, DDNSRecordMode, DDNSZone, Server } from '../../../lib/types'
import { formatDateTime, formatMonthDayHM } from '../../../lib/time'

const PROVIDER_LABELS: Record<DDNSProviderType, string> = {
  cloudflare: 'Cloudflare',
  dnspod: '腾讯云 DNS',
  aliyun: '阿里云 DNS',
  huaweicloud: '华为云 DNS',
}

const PROVIDER_OPTIONS: { value: DDNSProviderType; label: string }[] = [
  { value: 'cloudflare', label: 'Cloudflare' },
  { value: 'dnspod', label: '腾讯云 DNS' },
  { value: 'aliyun', label: '阿里云 DNS' },
  { value: 'huaweicloud', label: '华为云 DNS' },
]

const RECORD_MODE_OPTIONS: { value: DDNSRecordMode; label: string }[] = [
  { value: 'dual', label: '双栈 (A + AAAA)' },
  { value: 'ipv4', label: '仅 IPv4 (A)' },
  { value: 'ipv6', label: '仅 IPv6 (AAAA)' },
]

const RECORD_MODE_SHORT: Record<DDNSRecordMode, string> = {
  dual: 'A + AAAA',
  ipv4: 'A',
  ipv6: 'AAAA',
}

const TTL_OPTIONS: { value: number; label: string }[] = [
  { value: 0, label: '自动' },
  { value: 60, label: '1 分钟' },
  { value: 300, label: '5 分钟' },
  { value: 600, label: '10 分钟' },
  { value: 1800, label: '30 分钟' },
  { value: 3600, label: '1 小时' },
]

interface ProviderFormState {
  name: string
  type: DDNSProviderType
  api_token: string
  secret_id: string
  secret_key: string
  access_key_id: string
  access_key_secret: string
  access_key: string
  secret: string
  region: string
}

const EMPTY_PROVIDER_FORM: ProviderFormState = {
  name: '',
  type: 'cloudflare',
  api_token: '',
  secret_id: '',
  secret_key: '',
  access_key_id: '',
  access_key_secret: '',
  access_key: '',
  secret: '',
  region: '',
}

interface EditRecordFormState {
  server_id: number
  provider_id: number
  zone: string
  sub: string
  record_mode: DDNSRecordMode
  ttl: number
  proxied: boolean
  sync_server_address: boolean
  enabled: boolean
}

function slugifyServerName(name: string, id: number): string {
  const cleaned = name
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 32)
  return cleaned || `s${id}`
}

function providerOptionLabel(p: DDNSProvider): string {
  const typeLabel = PROVIDER_LABELS[p.type] || p.type
  return p.name.trim().toLowerCase() === typeLabel.toLowerCase() ? p.name : `${p.name} (${typeLabel})`
}

function buildDomain(sub: string, zone: string): string {
  const s = sub.trim().toLowerCase().replace(/\.+$/, '')
  const z = zone.trim().toLowerCase().replace(/\.+$/, '')
  if (!z) return s
  if (!s || s === '@') return z
  if (s === z || s.endsWith(`.${z}`)) return s
  return `${s}.${z}`
}

export default function DomainsPage() {
  const [providers, setProviders] = useState<DDNSProvider[]>([])
  const [records, setRecords] = useState<DDNSRecord[]>([])
  const [servers, setServers] = useState<Server[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [syncingID, setSyncingID] = useState<number | null>(null)
  const [testingID, setTestingID] = useState<number | null>(null)
  const [togglingIDs, setTogglingIDs] = useState<Set<number>>(() => new Set())

  const zonesCacheRef = useRef<Map<number, DDNSZone[]>>(new Map())
  const createZonesReqRef = useRef<{ generation: number; controller: AbortController | null }>({ generation: 0, controller: null })
  const editZonesReqRef = useRef<{ generation: number; controller: AbortController | null }>({ generation: 0, controller: null })

  // Provider manager & form dialog state
  const [provListOpen, setProvListOpen] = useState(false)
  const [provModalOpen, setProvModalOpen] = useState(false)
  const [editingProv, setEditingProv] = useState<DDNSProvider | null>(null)
  const [provSaving, setProvSaving] = useState(false)
  const [provTesting, setProvTesting] = useState(false)
  const [provForm, setProvForm] = useState<ProviderFormState>(EMPTY_PROVIDER_FORM)
  const [deletingProv, setDeletingProv] = useState<DDNSProvider | null>(null)
  const [deletingProvBusy, setDeletingProvBusy] = useState(false)

  // Unified create dialog state (1 or multiple servers)
  const [createOpen, setCreateOpen] = useState(false)
  const [createSaving, setCreateSaving] = useState(false)
  const [createProviderID, setCreateProviderID] = useState<number | undefined>(undefined)
  const [createZones, setCreateZones] = useState<DDNSZone[]>([])
  const [createZone, setCreateZone] = useState('')
  const [createMode, setCreateMode] = useState<DDNSRecordMode>('dual')
  const [createTTL, setCreateTTL] = useState<number>(0)
  const [createSelected, setCreateSelected] = useState<Record<number, boolean>>({})
  const [createSubs, setCreateSubs] = useState<Record<number, string>>({})

  // Edit single record dialog state
  const [editModalOpen, setEditModalOpen] = useState(false)
  const [editingRec, setEditingRec] = useState<DDNSRecord | null>(null)
  const [editSaving, setEditSaving] = useState(false)
  const [editZones, setEditZones] = useState<DDNSZone[]>([])
  const [editForm, setEditForm] = useState<EditRecordFormState>({
    server_id: 0,
    provider_id: 0,
    zone: '',
    sub: '',
    record_mode: 'dual',
    ttl: 0,
    proxied: false,
    sync_server_address: true,
    enabled: true,
  })

  // Delete record alert dialog state
  const [deletingRec, setDeletingRec] = useState<DDNSRecord | null>(null)
  const [deleteRemote, setDeleteRemote] = useState(false)
  const [deleting, setDeleting] = useState(false)

  const loadAll = useCallback(async (signal?: AbortSignal) => {
    setError(null)
    try {
      const [provs, recs, srvs] = await Promise.all([
        listDDNSProviders(signal),
        listDDNSRecords(undefined, signal),
        listServers(signal),
      ])
      if (signal?.aborted) return
      setProviders(provs)
      setRecords(recs)
      setServers(srvs)
    } catch (e) {
      if (!isCanceledRequest(e)) setError(errMsg(e))
    } finally {
      if (!signal?.aborted) setLoading(false)
    }
  }, [])

  useEffect(() => {
    const controller = new AbortController()
    void loadAll(controller.signal)
    return () => {
      controller.abort()
      createZonesReqRef.current.generation += 1
      createZonesReqRef.current.controller?.abort()
      editZonesReqRef.current.generation += 1
      editZonesReqRef.current.controller?.abort()
    }
  }, [loadAll])

  const loadZonesForProvider = useCallback(async (providerId: number, force = false, signal?: AbortSignal): Promise<DDNSZone[]> => {
    if (!force && zonesCacheRef.current.has(providerId)) {
      return zonesCacheRef.current.get(providerId) || []
    }
    const res = await testDDNSProviderByID(providerId, signal)
    const list = res.zones || []
    zonesCacheRef.current.set(providerId, list)
    return list
  }, [])

  const editProvider = useMemo(
    () => providers.find((p) => p.id === editForm.provider_id),
    [providers, editForm.provider_id],
  )

  const openCreateProvider = () => {
    setEditingProv(null)
    setProvForm(EMPTY_PROVIDER_FORM)
    setProvModalOpen(true)
  }

  const openEditProvider = (p: DDNSProvider) => {
    setEditingProv(p)
    setProvForm({
      ...EMPTY_PROVIDER_FORM,
      name: p.name,
      type: p.type,
      region: p.region || '',
    })
    setProvModalOpen(true)
  }

  const collectCredentials = (f: ProviderFormState): DDNSCredentialsInput => ({
    api_token: f.api_token.trim() || undefined,
    secret_id: f.secret_id.trim() || undefined,
    secret_key: f.secret_key.trim() || undefined,
    access_key_id: f.access_key_id.trim() || undefined,
    access_key_secret: f.access_key_secret.trim() || undefined,
    access_key: f.access_key.trim() || undefined,
    secret: f.secret.trim() || undefined,
    region: f.region.trim() || undefined,
  })

  const testProviderForm = async () => {
    setProvTesting(true)
    try {
      const creds = collectCredentials(provForm)
      const res = editingProv && !Object.values(creds).some(Boolean)
        ? await testDDNSProviderByID(editingProv.id)
        : await testDDNSProviderPayload({
            type: provForm.type,
            credentials: creds,
          })
      message.success(`连接成功（${res.zones?.length ?? 0} 个主域名）`)
    } catch (e) {
      message.error(errMsg(e))
    } finally {
      setProvTesting(false)
    }
  }

  const submitProvider = async (e?: React.FormEvent) => {
    e?.preventDefault()
    const name = provForm.name.trim()
    if (!name) {
      message.error('请输入账号名称')
      return
    }
    if (!editingProv) {
      if (provForm.type === 'cloudflare' && !provForm.api_token.trim()) {
        message.error('请输入 API Token')
        return
      }
      if (provForm.type === 'dnspod' && (!provForm.secret_id.trim() || !provForm.secret_key.trim())) {
        message.error('请输入 SecretId 和 SecretKey')
        return
      }
      if (provForm.type === 'aliyun' && (!provForm.access_key_id.trim() || !provForm.access_key_secret.trim())) {
        message.error('请输入 AccessKey ID 和 AccessKey Secret')
        return
      }
      if (provForm.type === 'huaweicloud' && (!provForm.access_key.trim() || !provForm.secret.trim())) {
        message.error('请输入 Access Key 和 Secret Key')
        return
      }
    }
    setProvSaving(true)
    try {
      const body = {
        name,
        type: provForm.type,
        credentials: collectCredentials(provForm),
      }
      if (editingProv) {
        await updateDDNSProvider(editingProv.id, body)
        zonesCacheRef.current.delete(editingProv.id)
        message.success('已更新 DNS 账号')
      } else {
        await createDDNSProvider(body)
        message.success('已添加 DNS 账号')
      }
      setProvModalOpen(false)
      await loadAll()
    } catch (err) {
      message.error(errMsg(err))
    } finally {
      setProvSaving(false)
    }
  }

  const confirmDeleteProvider = async () => {
    if (!deletingProv) return
    setDeletingProvBusy(true)
    try {
      await deleteDDNSProvider(deletingProv.id)
      zonesCacheRef.current.delete(deletingProv.id)
      message.success('已删除 DNS 账号')
      setDeletingProv(null)
      await loadAll()
    } catch (e) {
      message.error(errMsg(e))
    } finally {
      setDeletingProvBusy(false)
    }
  }

  const testSavedProvider = async (p: DDNSProvider) => {
    setTestingID(p.id)
    try {
      const zones = await loadZonesForProvider(p.id, true)
      message.success(`${p.name} 连接正常（${zones.length} 个主域名）`)
    } catch (e) {
      message.error(errMsg(e))
    } finally {
      setTestingID(null)
    }
  }

  const fetchZonesForCreate = useCallback(async (providerId: number) => {
    createZonesReqRef.current.controller?.abort()
    const controller = new AbortController()
    const generation = ++createZonesReqRef.current.generation
    createZonesReqRef.current.controller = controller
    try {
      const zones = await loadZonesForProvider(providerId, false, controller.signal)
      if (generation !== createZonesReqRef.current.generation || controller.signal.aborted) return
      setCreateZones(zones)
      if (zones.length > 0) {
        setCreateZone((prev) => prev || zones[0].name)
      }
    } catch (e) {
      if (generation !== createZonesReqRef.current.generation || isCanceledRequest(e)) return
      setCreateZones([])
      message.error(`加载主域名列表失败：${errMsg(e)}`)
    } finally {
      if (createZonesReqRef.current.controller === controller) createZonesReqRef.current.controller = null
    }
  }, [loadZonesForProvider])

  const openCreateModal = () => {
    if (providers.length === 0) {
      message.info('请先添加一个 DNS 账号')
      openCreateProvider()
      return
    }
    const firstProv = providers[0]
    const initSel: Record<number, boolean> = {}
    const initSubs: Record<number, string> = {}
    servers.forEach((s) => {
      initSel[s.id] = false
      initSubs[s.id] = slugifyServerName(s.name, s.id)
    })
    setCreateProviderID(firstProv.id)
    setCreateZones([])
    setCreateZone('')
    setCreateMode('dual')
    setCreateTTL(0)
    setCreateSelected(initSel)
    setCreateSubs(initSubs)
    setCreateOpen(true)
    void fetchZonesForCreate(firstProv.id)
  }

  const submitCreate = async () => {
    if (!createProviderID) {
      message.error('请选择 DNS 账号')
      return
    }
    const items = servers
      .filter((s) => createSelected[s.id])
      .map((s) => ({ server_id: s.id, domain: buildDomain(createSubs[s.id] || '', createZone) }))
      .filter((it) => it.domain)
    if (items.length === 0) {
      message.error('请至少勾选一台服务器并填写有效域名')
      return
    }
    setCreateSaving(true)
    try {
      await batchCreateDDNSRecords({
        provider_id: createProviderID,
        zone: createZone.trim(),
        record_mode: createMode,
        ttl: createTTL || 0,
        proxied: false,
        sync_server_address: true,
        items,
      })
      message.success(items.length === 1 ? '已添加解析记录并开始同步' : `已添加 ${items.length} 条解析记录并开始同步`)
      setCreateOpen(false)
      await loadAll()
    } catch (e) {
      message.error(errMsg(e))
    } finally {
      setCreateSaving(false)
    }
  }

  const fetchZonesForEdit = useCallback(async (providerId: number) => {
    editZonesReqRef.current.controller?.abort()
    const controller = new AbortController()
    const generation = ++editZonesReqRef.current.generation
    editZonesReqRef.current.controller = controller
    try {
      const zones = await loadZonesForProvider(providerId, false, controller.signal)
      if (generation !== editZonesReqRef.current.generation || controller.signal.aborted) return
      setEditZones(zones)
      if (zones.length > 0) {
        setEditForm((prev) => (prev.zone ? prev : { ...prev, zone: zones[0].name }))
      }
    } catch (e) {
      if (generation !== editZonesReqRef.current.generation || isCanceledRequest(e)) return
      setEditZones([])
      message.error(`加载主域名列表失败：${errMsg(e)}`)
    } finally {
      if (editZonesReqRef.current.controller === controller) editZonesReqRef.current.controller = null
    }
  }, [loadZonesForProvider])

  const openEditRecord = (rec: DDNSRecord) => {
    setEditingRec(rec)
    setEditZones([])
    const sub = rec.domain === rec.zone ? '@' : rec.domain.replace(new RegExp(`\\.${rec.zone.replace(/\./g, '\\.')}$`), '')
    setEditForm({
      server_id: rec.server_id,
      provider_id: rec.provider_id,
      zone: rec.zone,
      sub,
      record_mode: rec.record_mode,
      ttl: rec.ttl,
      proxied: rec.proxied,
      sync_server_address: rec.sync_server_address,
      enabled: rec.enabled,
    })
    setEditModalOpen(true)
    void fetchZonesForEdit(rec.provider_id)
  }

  const submitEditRecord = async (e?: React.FormEvent) => {
    e?.preventDefault()
    if (!editingRec) return
    const zone = editForm.zone.trim()
    const domain = buildDomain(editForm.sub, zone)
    if (!editForm.server_id) {
      message.error('请选择服务器')
      return
    }
    if (!editForm.provider_id) {
      message.error('请选择 DNS 账号')
      return
    }
    if (!zone || !domain) {
      message.error('请输入主域名与子域前缀')
      return
    }
    setEditSaving(true)
    try {
      await updateDDNSRecord(editingRec.id, {
        server_id: editForm.server_id,
        provider_id: editForm.provider_id,
        zone,
        domain,
        record_mode: editForm.record_mode,
        ttl: editForm.ttl || 0,
        proxied: editForm.proxied,
        sync_server_address: editForm.sync_server_address,
        enabled: editForm.enabled,
      })
      message.success('已更新解析记录')
      setEditModalOpen(false)
      await loadAll()
    } catch (err) {
      message.error(errMsg(err))
    } finally {
      setEditSaving(false)
    }
  }

  const doSyncNow = async (rec: DDNSRecord) => {
    setSyncingID(rec.id)
    try {
      await syncDDNSRecord(rec.id)
      message.success(`${rec.domain} 同步成功`)
      await loadAll()
    } catch (e) {
      message.error(errMsg(e))
      await loadAll()
    } finally {
      setSyncingID(null)
    }
  }

  const toggleRecordEnabled = async (rec: DDNSRecord, enabled: boolean) => {
    if (togglingIDs.has(rec.id)) return
    setTogglingIDs((prev) => new Set(prev).add(rec.id))
    try {
      await updateDDNSRecord(rec.id, { enabled })
      await loadAll()
    } catch (e) {
      message.error(errMsg(e))
    } finally {
      setTogglingIDs((prev) => {
        const next = new Set(prev)
        next.delete(rec.id)
        return next
      })
    }
  }

  const confirmDeleteRecord = async () => {
    if (!deletingRec) return
    setDeleting(true)
    try {
      const res = await deleteDDNSRecord(deletingRec.id, deleteRemote)
      if (res.warning) message.warning(`本地已删除，云端清理提示：${res.warning}`)
      else message.success('已删除解析记录')
      setDeletingRec(null)
      setDeleteRemote(false)
      await loadAll()
    } catch (e) {
      message.error(errMsg(e))
    } finally {
      setDeleting(false)
    }
  }

  const boundServerIDs = useMemo(() => new Set(records.map((r) => r.server_id)), [records])
  const sortedCreateServers = useMemo(() => {
    return [...servers].sort((a, b) => {
      const aBound = boundServerIDs.has(a.id) ? 1 : 0
      const bBound = boundServerIDs.has(b.id) ? 1 : 0
      return aBound - bBound
    })
  }, [servers, boundServerIDs])

  const selectedCount = useMemo(
    () => sortedCreateServers.filter((s) => createSelected[s.id]).length,
    [sortedCreateServers, createSelected],
  )
  const allSelected = sortedCreateServers.length > 0 && selectedCount === sortedCreateServers.length
  const editPreviewDomain = buildDomain(editForm.sub, editForm.zone)

  return (
    <div className="dom-page">
      <PageHeader
        title="域名"
        actions={
          <>
            <Button variant="outline" className="h-[34px] gap-1.5 px-3 text-[13px]" onClick={() => setProvListOpen(true)}>
              <KeyRound className="size-3.5" />
              DNS 账号
            </Button>
            <Button
              className="h-[34px] gap-1.5 px-3 text-[13px]"
              onClick={openCreateModal}
              disabled={servers.length === 0}
            >
              <Plus className="size-3.5" />
              新增解析
            </Button>
          </>
        }
      />

      <RequestState loading={loading} error={error} hasData={records.length > 0 || providers.length > 0} onRetry={() => void loadAll()}>
        <div className="overflow-hidden rounded-[var(--app-radius)] border border-[var(--console-border)] bg-[var(--console-container)]">
          <Table>
            <TableHeader>
              <TableRow className="border-b border-[var(--console-border)] bg-[var(--console-surface)] hover:bg-[var(--console-surface)]">
                <TableHead className="h-10 px-4 text-xs font-medium text-[var(--console-muted)]">域名</TableHead>
                <TableHead className="hidden h-10 px-4 text-xs font-medium text-[var(--console-muted)] sm:table-cell">服务器</TableHead>
                <TableHead className="hidden h-10 px-4 text-xs font-medium text-[var(--console-muted)] md:table-cell">解析 IP</TableHead>
                <TableHead className="h-10 w-[88px] px-3 text-xs font-medium text-[var(--console-muted)] sm:w-[110px] sm:px-4">状态</TableHead>
                <TableHead className="hidden h-10 w-[120px] px-4 text-xs font-medium text-[var(--console-muted)] lg:table-cell">上次同步</TableHead>
                <TableHead className="h-10 w-[132px] px-3 text-right text-xs font-medium text-[var(--console-muted)] sm:w-[160px] sm:px-4">操作</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {records.length === 0 ? (
                <TableRow className="hover:bg-transparent">
                  <TableCell colSpan={6} className="h-24 text-center text-[13px] text-[var(--console-faint)]">
                    暂无解析记录
                  </TableCell>
                </TableRow>
              ) : (
                records.map((rec) => {
                  const showV4 = rec.record_mode === 'ipv4' || rec.record_mode === 'dual'
                  const showV6 = rec.record_mode === 'ipv6' || rec.record_mode === 'dual'
                  return (
                    <TableRow key={rec.id} className="border-b border-[var(--console-border)] last:border-0 hover:bg-[var(--console-surface)]/70">
                      <TableCell className="px-4 py-3">
                        <div className="flex flex-col gap-0.5">
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span className="mono font-medium text-[var(--console-ink)]">{rec.domain}</span>
                            {rec.sync_server_address && <span className="ui-tag">主地址</span>}
                            {rec.proxied && <span className="ui-tag">代理</span>}
                          </div>
                          <span className="text-xs text-[var(--console-faint)]">
                            {rec.provider_name || '—'} · {RECORD_MODE_SHORT[rec.record_mode] || rec.record_mode}
                          </span>
                        </div>
                      </TableCell>
                      <TableCell className="hidden px-4 py-3 sm:table-cell">
                        <Link
                          className="entity-link inline-flex items-center gap-1.5"
                          to={`/admin/servers/${rec.server_id}`}
                        >
                          <i className={`app-dot${rec.server_online ? '' : ' is-off'}`} />
                          <span>{rec.server_name || `#${rec.server_id}`}</span>
                        </Link>
                      </TableCell>
                      <TableCell className="hidden px-4 py-3 md:table-cell">
                        <div className="mono flex flex-col gap-0.5 text-xs">
                          {showV4 && <span>A: {rec.last_ipv4 || rec.server_public_ip || '—'}</span>}
                          {showV6 && <span className="text-[var(--console-muted)]">AAAA: {rec.last_ipv6 || rec.server_public_ipv6 || '—'}</span>}
                        </div>
                      </TableCell>
                      <TableCell className="px-3 py-3 sm:px-4">
                        {!rec.enabled || rec.status === 'disabled' ? (
                          <Status>已停用</Status>
                        ) : rec.status === 'synced' ? (
                          <Status tone="ok">已同步</Status>
                        ) : rec.status === 'error' ? (
                          rec.last_error
                            ? <StatusDetail tone="error" label="失败" detail={rec.last_error} />
                            : <Status tone="error">失败</Status>
                        ) : rec.last_error ? (
                          <StatusDetail tone="warn" label="待同步" detail={rec.last_error} />
                        ) : (
                          <Status tone="warn">待同步</Status>
                        )}
                      </TableCell>
                      <TableCell className="hidden px-4 py-3 lg:table-cell">
                        <span
                          className="text-[13px] text-[var(--console-muted)]"
                          title={rec.last_synced_at ? formatDateTime(rec.last_synced_at) : undefined}
                        >
                          {rec.last_synced_at ? formatMonthDayHM(rec.last_synced_at) : '—'}
                        </span>
                      </TableCell>
                      <TableCell className="px-3 py-3 text-right sm:px-4">
                        <div className="inline-flex items-center justify-end gap-1">
                          <Switch
                            size="sm"
                            checked={rec.enabled}
                            disabled={togglingIDs.has(rec.id)}
                            aria-label={`启用 ${rec.domain}`}
                            onCheckedChange={(checked) => void toggleRecordEnabled(rec, checked)}
                          />
                          <Tooltip>
                            <TooltipTrigger asChild>
                              <Button
                                variant="ghost"
                                size="icon-sm"
                                className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                                disabled={syncingID === rec.id}
                                aria-label={`同步 ${rec.domain}`}
                                onClick={() => void doSyncNow(rec)}
                              >
                                <RefreshCw className={`size-3.5${syncingID === rec.id ? ' animate-spin' : ''}`} />
                              </Button>
                            </TooltipTrigger>
                            <TooltipContent>立即同步</TooltipContent>
                          </Tooltip>
                          <Tooltip>
                            <TooltipTrigger asChild>
                              <Button
                                variant="ghost"
                                size="icon-sm"
                                className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                                aria-label={`编辑 ${rec.domain}`}
                                onClick={() => openEditRecord(rec)}
                              >
                                <Pencil className="size-3.5" />
                              </Button>
                            </TooltipTrigger>
                            <TooltipContent>编辑</TooltipContent>
                          </Tooltip>
                          <Tooltip>
                            <TooltipTrigger asChild>
                              <Button
                                variant="ghost"
                                size="icon-sm"
                                className="size-7 text-[var(--console-muted)] hover:text-[var(--console-error)]"
                                aria-label={`删除 ${rec.domain}`}
                                onClick={() => { setDeletingRec(rec); setDeleteRemote(false) }}
                              >
                                <Trash2 className="size-3.5" />
                              </Button>
                            </TooltipTrigger>
                            <TooltipContent>删除</TooltipContent>
                          </Tooltip>
                        </div>
                      </TableCell>
                    </TableRow>
                  )
                })
              )}
            </TableBody>
          </Table>
        </div>
      </RequestState>

      {/* Provider Manager Dialog */}
      <Dialog open={provListOpen} onOpenChange={setProvListOpen}>
        <DialogContent className="gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[600px]">
          <DialogHeader>
            <DialogTitle className="text-[15px] font-semibold">DNS 账号</DialogTitle>
          </DialogHeader>
          <div className="overflow-hidden rounded-[var(--app-radius-pop)] border border-[var(--console-border)]">
            <Table>
              <TableHeader>
                <TableRow className="border-b border-[var(--console-border)] bg-[var(--console-surface)] hover:bg-[var(--console-surface)]">
                  <TableHead className="h-9 px-3 text-xs font-medium text-[var(--console-muted)]">名称</TableHead>
                  <TableHead className="h-9 px-3 text-xs font-medium text-[var(--console-muted)]">服务商</TableHead>
                  <TableHead className="h-9 px-3 text-xs font-medium text-[var(--console-muted)]">凭据</TableHead>
                  <TableHead className="h-9 w-[68px] px-3 text-right text-xs font-medium text-[var(--console-muted)]">解析数</TableHead>
                  <TableHead className="h-9 w-[128px] px-3 text-right text-xs font-medium text-[var(--console-muted)]">操作</TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {providers.length === 0 ? (
                  <TableRow className="hover:bg-transparent">
                    <TableCell colSpan={5} className="h-20 text-center text-[13px] text-[var(--console-faint)]">
                      暂无 DNS 账号
                    </TableCell>
                  </TableRow>
                ) : (
                  providers.map((p) => (
                    <TableRow key={p.id} className="border-b border-[var(--console-border)] last:border-0">
                      <TableCell className="px-3 py-2.5 font-medium">{p.name}</TableCell>
                      <TableCell className="px-3 py-2.5">
                        <span className="ui-tag">{PROVIDER_LABELS[p.type] || p.type}</span>
                      </TableCell>
                      <TableCell className="mono px-3 py-2.5 text-xs text-[var(--console-muted)]">
                        {p.credential_hint || '—'}
                      </TableCell>
                      <TableCell className="mono px-3 py-2.5 text-right text-xs">{p.record_count}</TableCell>
                      <TableCell className="px-3 py-2.5 text-right">
                        <div className="inline-flex items-center justify-end gap-0.5">
                          <Button
                            variant="ghost"
                            size="sm"
                            className="h-7 px-2 text-xs text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                            loading={testingID === p.id}
                            onClick={() => void testSavedProvider(p)}
                          >
                            测试
                          </Button>
                          <Button
                            variant="ghost"
                            size="icon-sm"
                            className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                            aria-label={`编辑 ${p.name}`}
                            onClick={() => openEditProvider(p)}
                          >
                            <Pencil className="size-3.5" />
                          </Button>
                          <Button
                            variant="ghost"
                            size="icon-sm"
                            className="size-7 text-[var(--console-muted)] hover:text-[var(--console-error)]"
                            aria-label={`删除 ${p.name}`}
                            onClick={() => setDeletingProv(p)}
                          >
                            <Trash2 className="size-3.5" />
                          </Button>
                        </div>
                      </TableCell>
                    </TableRow>
                  ))
                )}
              </TableBody>
            </Table>
          </div>
          <DialogFooter className="gap-2">
            <Button variant="outline" className="h-[34px] px-3.5 text-[13px]" onClick={() => setProvListOpen(false)}>
              关闭
            </Button>
            <Button className="h-[34px] gap-1.5 px-3.5 text-[13px]" onClick={openCreateProvider}>
              <Plus className="size-3.5" />
              新增账号
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Provider Form Dialog */}
      <Dialog open={provModalOpen} onOpenChange={setProvModalOpen}>
        <DialogContent className="gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[440px]">
          <DialogHeader>
            <DialogTitle className="text-[15px] font-semibold">
              {editingProv ? `编辑 ${editingProv.name}` : '新增 DNS 账号'}
            </DialogTitle>
          </DialogHeader>
          <form onSubmit={(e) => void submitProvider(e)} className="flex flex-col gap-4">
            <div className="flex flex-col gap-1.5">
              <Label htmlFor="prov-name" className="text-[13px] font-medium text-[var(--console-muted)]">名称</Label>
              <Input
                id="prov-name"
                className="h-[34px]"
                value={provForm.name}
                onChange={(e) => setProvForm((f) => ({ ...f, name: e.target.value }))}
              />
            </div>

            <div className="flex flex-col gap-1.5">
              <Label className="text-[13px] font-medium text-[var(--console-muted)]">服务商</Label>
              <SimpleSelect
                value={provForm.type}
                disabled={!!editingProv}
                options={PROVIDER_OPTIONS}
                onValueChange={(v) => setProvForm((f) => ({ ...f, type: v as DDNSProviderType }))}
              />
            </div>

            {provForm.type === 'cloudflare' && (
              <div className="flex flex-col gap-1.5">
                <Label htmlFor="prov-cf-token" className="text-[13px] font-medium text-[var(--console-muted)]">API Token</Label>
                <Input
                  id="prov-cf-token"
                  type="password"
                  className="h-[34px]"
                  value={provForm.api_token}
                  onChange={(e) => setProvForm((f) => ({ ...f, api_token: e.target.value }))}
                />
              </div>
            )}

            {provForm.type === 'dnspod' && (
              <>
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="prov-dp-id" className="text-[13px] font-medium text-[var(--console-muted)]">SecretId</Label>
                  <Input
                    id="prov-dp-id"
                    className="h-[34px]"
                    value={provForm.secret_id}
                    onChange={(e) => setProvForm((f) => ({ ...f, secret_id: e.target.value }))}
                  />
                </div>
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="prov-dp-key" className="text-[13px] font-medium text-[var(--console-muted)]">SecretKey</Label>
                  <Input
                    id="prov-dp-key"
                    type="password"
                    className="h-[34px]"
                    value={provForm.secret_key}
                    onChange={(e) => setProvForm((f) => ({ ...f, secret_key: e.target.value }))}
                  />
                </div>
              </>
            )}

            {provForm.type === 'aliyun' && (
              <>
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="prov-ali-id" className="text-[13px] font-medium text-[var(--console-muted)]">AccessKey ID</Label>
                  <Input
                    id="prov-ali-id"
                    className="h-[34px]"
                    value={provForm.access_key_id}
                    onChange={(e) => setProvForm((f) => ({ ...f, access_key_id: e.target.value }))}
                  />
                </div>
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="prov-ali-secret" className="text-[13px] font-medium text-[var(--console-muted)]">AccessKey Secret</Label>
                  <Input
                    id="prov-ali-secret"
                    type="password"
                    className="h-[34px]"
                    value={provForm.access_key_secret}
                    onChange={(e) => setProvForm((f) => ({ ...f, access_key_secret: e.target.value }))}
                  />
                </div>
              </>
            )}

            {provForm.type === 'huaweicloud' && (
              <>
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="prov-hw-ak" className="text-[13px] font-medium text-[var(--console-muted)]">Access Key (AK)</Label>
                  <Input
                    id="prov-hw-ak"
                    className="h-[34px]"
                    value={provForm.access_key}
                    onChange={(e) => setProvForm((f) => ({ ...f, access_key: e.target.value }))}
                  />
                </div>
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="prov-hw-sk" className="text-[13px] font-medium text-[var(--console-muted)]">Secret Key (SK)</Label>
                  <Input
                    id="prov-hw-sk"
                    type="password"
                    className="h-[34px]"
                    value={provForm.secret}
                    onChange={(e) => setProvForm((f) => ({ ...f, secret: e.target.value }))}
                  />
                </div>
                <div className="flex flex-col gap-1.5">
                  <Label htmlFor="prov-hw-region" className="text-[13px] font-medium text-[var(--console-muted)]">区域</Label>
                  <Input
                    id="prov-hw-region"
                    className="h-[34px]"
                    value={provForm.region}
                    onChange={(e) => setProvForm((f) => ({ ...f, region: e.target.value }))}
                  />
                </div>
              </>
            )}

            <DialogFooter className="mt-1 gap-2">
              <Button
                type="button"
                variant="outline"
                className="h-[34px] px-3.5 text-[13px]"
                loading={provTesting}
                onClick={() => void testProviderForm()}
              >
                测试连接
              </Button>
              <Button
                type="button"
                variant="outline"
                className="h-[34px] px-3.5 text-[13px]"
                onClick={() => setProvModalOpen(false)}
              >
                取消
              </Button>
              <Button type="submit" className="h-[34px] px-3.5 text-[13px]" loading={provSaving}>
                保存
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Unified Create Dialog — fixed 4-row direct server list */}
      <Dialog open={createOpen} onOpenChange={setCreateOpen}>
        <DialogContent className="gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[600px]">
          <DialogHeader>
            <DialogTitle className="text-[15px] font-semibold">新增解析</DialogTitle>
          </DialogHeader>

          <div className="flex flex-col gap-3.5">
            <div className="grid grid-cols-1 gap-x-4 gap-y-3 sm:grid-cols-2">
              <div className="flex flex-col gap-1.5">
                <Label className="text-[13px] font-medium text-[var(--console-muted)]">DNS 账号</Label>
                <SimpleSelect
                  value={createProviderID ? String(createProviderID) : undefined}
                  options={providers.map((p) => ({ value: String(p.id), label: providerOptionLabel(p) }))}
                  onValueChange={(v) => {
                    const pid = Number(v)
                    setCreateProviderID(pid)
                    setCreateZones([])
                    setCreateZone('')
                    void fetchZonesForCreate(pid)
                  }}
                />
              </div>

              <div className="flex flex-col gap-1.5">
                <Label className="text-[13px] font-medium text-[var(--console-muted)]">主域名</Label>
                {createZones.length > 0 ? (
                  <SimpleSelect
                    value={createZone || undefined}
                    options={createZones.map((z) => ({ value: z.name, label: z.name }))}
                    onValueChange={setCreateZone}
                  />
                ) : (
                  <Input
                    className="h-[34px]"
                    value={createZone}
                    onChange={(e) => setCreateZone(e.target.value)}
                  />
                )}
              </div>

              <div className="flex flex-col gap-1.5">
                <Label className="text-[13px] font-medium text-[var(--console-muted)]">记录类型</Label>
                <SimpleSelect
                  value={createMode}
                  options={RECORD_MODE_OPTIONS}
                  onValueChange={(v) => setCreateMode(v as DDNSRecordMode)}
                />
              </div>

              <div className="flex flex-col gap-1.5">
                <Label className="text-[13px] font-medium text-[var(--console-muted)]">TTL</Label>
                <SimpleSelect
                  value={String(createTTL)}
                  options={TTL_OPTIONS.map((opt) => ({ value: String(opt.value), label: opt.label }))}
                  onValueChange={(v) => setCreateTTL(Number(v || 0))}
                />
              </div>
            </div>

            <div>
              <div className="mb-1.5 flex items-center justify-between">
                <span className="text-[13px] font-medium text-[var(--console-muted)]">服务器</span>
                <button
                  type="button"
                  onClick={() => {
                    const nextVal = !allSelected
                    const next: Record<number, boolean> = {}
                    sortedCreateServers.forEach((s) => { next[s.id] = nextVal })
                    setCreateSelected(next)
                  }}
                  className="cursor-pointer border-0 bg-transparent px-1 py-0.5 text-[12.5px] text-[var(--console-muted)] transition-colors hover:text-[var(--console-ink)]"
                >
                  {allSelected ? '取消全选' : '全选'}
                </button>
              </div>

              {/* Fixed-height (4 rows) server list — zero modal height shift */}
              <div className="box-border flex h-[168px] flex-col gap-2 overflow-y-auto overscroll-contain rounded-[var(--app-radius-pop)] border border-[var(--console-border)] bg-[var(--console-surface)] p-2">
                {sortedCreateServers.map((s) => {
                  const checked = !!createSelected[s.id]
                  const isBound = boundServerIDs.has(s.id)
                  return (
                    <div
                      key={s.id}
                      className="grid shrink-0 grid-cols-[18px_minmax(0,1fr)] items-center gap-x-2 gap-y-1.5 sm:h-8 sm:grid-cols-[18px_140px_minmax(0,1fr)]"
                    >
                      <Checkbox
                        checked={checked}
                        onCheckedChange={(v) => setCreateSelected((prev) => ({ ...prev, [s.id]: v === true }))}
                      />
                      <span
                        onClick={() => setCreateSelected((prev) => ({ ...prev, [s.id]: !prev[s.id] }))}
                        className="inline-flex min-w-0 cursor-pointer items-center gap-1.5"
                      >
                        <i className={`app-dot${s.online ? '' : ' is-off'}`} />
                        <span
                          className={`truncate text-[13px] font-medium ${checked ? 'text-[var(--console-ink)]' : 'text-[var(--console-muted)]'}`}
                        >
                          {s.name}
                        </span>
                        {isBound && <span className="ui-tag h-[18px] px-1.5 text-[11px]">已绑</span>}
                      </span>
                      <div
                        className={`col-span-2 flex h-8 items-center overflow-hidden rounded-[var(--app-radius-control)] border transition-[opacity,border-color] duration-150 sm:col-span-1 ${
                          checked
                            ? 'border-[var(--console-border-strong)] bg-[var(--console-container)] opacity-100'
                            : 'border-[var(--console-border)] bg-transparent opacity-55'
                        }`}
                      >
                        <input
                          type="text"
                          value={createSubs[s.id] ?? ''}
                          disabled={!checked}
                          onChange={(e) => setCreateSubs((prev) => ({ ...prev, [s.id]: e.target.value }))}
                          aria-label={`${s.name} 子域前缀`}
                          className="mono h-full min-w-0 flex-1 border-0 bg-transparent px-2.5 text-[12.5px] text-[var(--console-ink)] outline-none"
                        />
                        {createZone && (
                          <span className="mono inline-flex h-full items-center border-l border-[var(--console-border)] bg-[var(--console-surface)] px-2 text-xs whitespace-nowrap text-[var(--console-muted)]">
                            .{createZone}
                          </span>
                        )}
                      </div>
                    </div>
                  )
                })}
              </div>
            </div>
          </div>

          <DialogFooter className="gap-2">
            <Button variant="outline" className="h-[34px] px-3.5 text-[13px]" onClick={() => setCreateOpen(false)}>
              取消
            </Button>
            <Button
              className="h-[34px] px-3.5 text-[13px]"
              disabled={selectedCount === 0}
              loading={createSaving}
              onClick={() => void submitCreate()}
            >
              保存
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      {/* Edit Single Record Dialog */}
      <Dialog open={editModalOpen} onOpenChange={setEditModalOpen}>
        <DialogContent className="gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[440px]">
          <DialogHeader>
            <DialogTitle className="text-[15px] font-semibold">
              {editingRec ? `编辑 ${editingRec.domain}` : '编辑解析'}
            </DialogTitle>
          </DialogHeader>
          <form onSubmit={(e) => void submitEditRecord(e)} className="flex flex-col gap-3.5">
            <div className="flex flex-col gap-1.5">
              <Label className="text-[13px] font-medium text-[var(--console-muted)]">服务器</Label>
              <SimpleSelect
                value={editForm.server_id ? String(editForm.server_id) : undefined}
                options={servers.map((s) => ({
                  value: String(s.id),
                  label: `${s.name}${s.public_ip ? ` (${s.public_ip})` : ''}`,
                }))}
                onValueChange={(v) => setEditForm((f) => ({ ...f, server_id: Number(v) }))}
              />
            </div>

            <div className="flex flex-col gap-1.5">
              <Label className="text-[13px] font-medium text-[var(--console-muted)]">DNS 账号</Label>
              <SimpleSelect
                value={editForm.provider_id ? String(editForm.provider_id) : undefined}
                options={providers.map((p) => ({ value: String(p.id), label: providerOptionLabel(p) }))}
                onValueChange={(v) => {
                  const pid = Number(v)
                  setEditForm((f) => ({ ...f, provider_id: pid, zone: '' }))
                  setEditZones([])
                  void fetchZonesForEdit(pid)
                }}
              />
            </div>

            <div className="flex flex-col gap-1.5">
              <Label className="text-[13px] font-medium text-[var(--console-muted)]">主域名</Label>
              {editZones.length > 0 ? (
                <SimpleSelect
                  value={editForm.zone || undefined}
                  options={editZones.map((z) => ({ value: z.name, label: z.name }))}
                  onValueChange={(z) => setEditForm((f) => ({ ...f, zone: z }))}
                />
              ) : (
                <Input
                  className="h-[34px]"
                  value={editForm.zone}
                  onChange={(e) => setEditForm((f) => ({ ...f, zone: e.target.value }))}
                />
              )}
            </div>

            <div className="flex flex-col gap-1.5">
              <Label htmlFor="edit-sub" className="text-[13px] font-medium text-[var(--console-muted)]">子域前缀</Label>
              <Input
                id="edit-sub"
                className="h-[34px]"
                value={editForm.sub}
                onChange={(e) => setEditForm((f) => ({ ...f, sub: e.target.value }))}
              />
              {editPreviewDomain && (
                <div className="mono text-xs text-[var(--console-muted)]">{editPreviewDomain}</div>
              )}
            </div>

            <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
              <div className="flex flex-col gap-1.5">
                <Label className="text-[13px] font-medium text-[var(--console-muted)]">记录类型</Label>
                <SimpleSelect
                  value={editForm.record_mode}
                  options={RECORD_MODE_OPTIONS}
                  onValueChange={(v) => setEditForm((f) => ({ ...f, record_mode: v as DDNSRecordMode }))}
                />
              </div>

              <div className="flex flex-col gap-1.5">
                <Label className="text-[13px] font-medium text-[var(--console-muted)]">TTL</Label>
                <SimpleSelect
                  value={String(editForm.ttl)}
                  options={TTL_OPTIONS.map((opt) => ({ value: String(opt.value), label: opt.label }))}
                  onValueChange={(v) => setEditForm((f) => ({ ...f, ttl: Number(v || 0) }))}
                />
              </div>
            </div>

            {editProvider?.type === 'cloudflare' && (
              <div className="flex items-center justify-between py-0.5">
                <Label htmlFor="edit-proxied" className="text-[13px] font-medium text-[var(--console-muted)]">Cloudflare 代理</Label>
                <Switch
                  id="edit-proxied"
                  checked={editForm.proxied}
                  onCheckedChange={(v) => setEditForm((f) => ({ ...f, proxied: v }))}
                />
              </div>
            )}

            <div className="flex items-center justify-between py-0.5">
              <Label htmlFor="edit-sync-addr" className="text-[13px] font-medium text-[var(--console-muted)]">设为服务器连接域名</Label>
              <Switch
                id="edit-sync-addr"
                checked={editForm.sync_server_address}
                onCheckedChange={(v) => setEditForm((f) => ({ ...f, sync_server_address: v }))}
              />
            </div>

            <DialogFooter className="mt-1 gap-2">
              <Button type="button" variant="outline" className="h-[34px] px-3.5 text-[13px]" onClick={() => setEditModalOpen(false)}>
                取消
              </Button>
              <Button type="submit" className="h-[34px] px-3.5 text-[13px]" loading={editSaving}>
                保存
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      {/* Delete Provider AlertDialog */}
      <AlertDialog open={!!deletingProv} onOpenChange={(open) => { if (!open) setDeletingProv(null) }}>
        <AlertDialogContent className="rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] sm:max-w-[420px]">
          <AlertDialogHeader>
            <AlertDialogTitle className="text-[15px] font-semibold">
              {deletingProv ? `删除 ${deletingProv.name}？` : ''}
            </AlertDialogTitle>
            <AlertDialogDescription>
              删除后该 DNS 账号凭据将被移除。
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel className="h-[34px] px-3.5 text-[13px]">取消</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              className="h-[34px] px-3.5 text-[13px]"
              disabled={deletingProvBusy}
              onClick={(e) => {
                e.preventDefault()
                void confirmDeleteProvider()
              }}
            >
              删除
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      {/* Delete Record AlertDialog */}
      <AlertDialog
        open={!!deletingRec}
        onOpenChange={(open) => {
          if (!open) {
            setDeletingRec(null)
            setDeleteRemote(false)
          }
        }}
      >
        <AlertDialogContent className="rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] sm:max-w-[420px]">
          <AlertDialogHeader>
            <AlertDialogTitle className="text-[15px] font-semibold">
              {deletingRec ? `删除 ${deletingRec.domain}？` : ''}
            </AlertDialogTitle>
            <AlertDialogDescription>
              将移除该条 DDNS 绑定记录，默认保留云端 DNS 解析。
            </AlertDialogDescription>
          </AlertDialogHeader>
          <label className="inline-flex cursor-pointer items-center gap-2 text-[13px]">
            <Checkbox checked={deleteRemote} onCheckedChange={(v) => setDeleteRemote(v === true)} />
            <span>同时删除云端 DNS 解析记录</span>
          </label>
          <AlertDialogFooter>
            <AlertDialogCancel className="h-[34px] px-3.5 text-[13px]">取消</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              className="h-[34px] px-3.5 text-[13px]"
              disabled={deleting}
              onClick={(e) => {
                e.preventDefault()
                void confirmDeleteRecord()
              }}
            >
              删除
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}
