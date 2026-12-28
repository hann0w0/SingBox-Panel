import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { KeyRound, Pencil, Plus, RefreshCw, Trash2 } from 'lucide-react'
import { Button, Checkbox, Form, Input, Modal, Select, Switch, Table, Tooltip, message } from '../../../components/kit'
import { PageHeader, Status, StatusDetail } from '../../../components/kit/Page'
import { MODAL_MD, MODAL_SM } from '../../../components/kit/modal'
import { RequestState } from '../../../components/RequestState'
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

  const zonesCacheRef = useRef<Map<number, DDNSZone[]>>(new Map())

  // Provider manager & form modal state
  const [provListOpen, setProvListOpen] = useState(false)
  const [provModalOpen, setProvModalOpen] = useState(false)
  const [editingProv, setEditingProv] = useState<DDNSProvider | null>(null)
  const [provSaving, setProvSaving] = useState(false)
  const [provTesting, setProvTesting] = useState(false)
  const [provForm] = Form.useForm<Record<string, any>>()
  const watchedProvType = (Form.useWatch('type', provForm) || 'cloudflare') as DDNSProviderType

  // Unified create modal state (supports 1 or multiple servers)
  const [createOpen, setCreateOpen] = useState(false)
  const [createSaving, setCreateSaving] = useState(false)
  const [createProviderID, setCreateProviderID] = useState<number | undefined>(undefined)
  const [createZones, setCreateZones] = useState<DDNSZone[]>([])
  const [createZone, setCreateZone] = useState('')
  const [createMode, setCreateMode] = useState<DDNSRecordMode>('dual')
  const [createTTL, setCreateTTL] = useState<number>(0)
  const [createSelected, setCreateSelected] = useState<Record<number, boolean>>({})
  const [createSubs, setCreateSubs] = useState<Record<number, string>>({})

  // Edit single record modal state
  const [editModalOpen, setEditModalOpen] = useState(false)
  const [editingRec, setEditingRec] = useState<DDNSRecord | null>(null)
  const [editSaving, setEditSaving] = useState(false)
  const [editZones, setEditZones] = useState<DDNSZone[]>([])
  const [editForm] = Form.useForm<Record<string, any>>()
  const watchedEditProvID = Form.useWatch('provider_id', editForm) as number | undefined
  const watchedEditZone = (Form.useWatch('zone', editForm) || '') as string
  const watchedEditSub = (Form.useWatch('sub', editForm) || '') as string

  // Delete record modal state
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
    return () => controller.abort()
  }, [loadAll])

  const loadZonesForProvider = useCallback(async (providerId: number, force = false): Promise<DDNSZone[]> => {
    if (!force && zonesCacheRef.current.has(providerId)) {
      return zonesCacheRef.current.get(providerId) || []
    }
    const res = await testDDNSProviderByID(providerId)
    const list = res.zones || []
    zonesCacheRef.current.set(providerId, list)
    return list
  }, [])

  const editProvider = useMemo(
    () => providers.find((p) => p.id === watchedEditProvID),
    [providers, watchedEditProvID],
  )

  const openCreateProvider = () => {
    setEditingProv(null)
    provForm.resetFields()
    provForm.setFieldsValue({ type: 'cloudflare' })
    setProvModalOpen(true)
  }

  const openEditProvider = (p: DDNSProvider) => {
    setEditingProv(p)
    provForm.resetFields()
    provForm.setFieldsValue({
      name: p.name,
      type: p.type,
      region: p.region || '',
    })
    setProvModalOpen(true)
  }

  const collectCredentials = (values: Record<string, any>): DDNSCredentialsInput => ({
    api_token: values.api_token?.trim() || undefined,
    secret_id: values.secret_id?.trim() || undefined,
    secret_key: values.secret_key?.trim() || undefined,
    access_key_id: values.access_key_id?.trim() || undefined,
    access_key_secret: values.access_key_secret?.trim() || undefined,
    access_key: values.access_key?.trim() || undefined,
    secret: values.secret?.trim() || undefined,
    region: values.region?.trim() || undefined,
  })

  const testProviderForm = async () => {
    const values = provForm.getFieldsValue()
    setProvTesting(true)
    try {
      const res = editingProv && !Object.values(collectCredentials(values)).some(Boolean)
        ? await testDDNSProviderByID(editingProv.id)
        : await testDDNSProviderPayload({
            type: (values.type || 'cloudflare') as DDNSProviderType,
            credentials: collectCredentials(values),
          })
      message.success(`连接成功（${res.zones?.length ?? 0} 个主域名）`)
    } catch (e) {
      message.error(errMsg(e))
    } finally {
      setProvTesting(false)
    }
  }

  const submitProvider = async () => {
    try {
      const values = await provForm.validateFields()
      setProvSaving(true)
      const body = {
        name: String(values.name || '').trim(),
        type: values.type as DDNSProviderType,
        credentials: collectCredentials(values),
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
    } catch (e: any) {
      if (!e?.errorFields) message.error(errMsg(e))
    } finally {
      setProvSaving(false)
    }
  }

  const removeProvider = (p: DDNSProvider) => {
    Modal.confirm({
      title: `删除 ${p.name}？`,
      content: '删除后该 DNS 账号凭据将被移除。',
      okText: '删除',
      okButtonProps: { danger: true },
      cancelText: '取消',
      onOk: async () => {
        try {
          await deleteDDNSProvider(p.id)
          zonesCacheRef.current.delete(p.id)
          message.success('已删除 DNS 账号')
          await loadAll()
        } catch (e) {
          message.error(errMsg(e))
        }
      },
    })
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
    try {
      const zones = await loadZonesForProvider(providerId)
      setCreateZones(zones)
      if (zones.length > 0) {
        setCreateZone((prev) => prev || zones[0].name)
      }
    } catch {
      setCreateZones([])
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
    try {
      const zones = await loadZonesForProvider(providerId)
      setEditZones(zones)
      if (!editForm.getFieldValue('zone') && zones.length > 0) {
        editForm.setFieldValue('zone', zones[0].name)
      }
    } catch {
      setEditZones([])
    }
  }, [loadZonesForProvider, editForm])

  const openEditRecord = (rec: DDNSRecord) => {
    setEditingRec(rec)
    setEditZones([])
    editForm.resetFields()
    const sub = rec.domain === rec.zone ? '@' : rec.domain.replace(new RegExp(`\\.${rec.zone.replace(/\./g, '\\.')}$`), '')
    editForm.setFieldsValue({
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

  const submitEditRecord = async () => {
    if (!editingRec) return
    try {
      const values = await editForm.validateFields()
      setEditSaving(true)
      const zone = String(values.zone || '').trim()
      const domain = buildDomain(String(values.sub || ''), zone)
      if (!domain) {
        message.error('请输入域名或子域前缀')
        return
      }
      await updateDDNSRecord(editingRec.id, {
        server_id: Number(values.server_id),
        provider_id: Number(values.provider_id),
        zone,
        domain,
        record_mode: values.record_mode as DDNSRecordMode,
        ttl: Number(values.ttl || 0),
        proxied: !!values.proxied,
        sync_server_address: !!values.sync_server_address,
        enabled: values.enabled !== false,
      })
      message.success('已更新解析记录')
      setEditModalOpen(false)
      await loadAll()
    } catch (e: any) {
      if (!e?.errorFields) message.error(errMsg(e))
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
    try {
      await updateDDNSRecord(rec.id, { enabled })
      await loadAll()
    } catch (e) {
      message.error(errMsg(e))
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
  const editPreviewDomain = buildDomain(watchedEditSub, watchedEditZone)

  return (
    <div className="dom-page">
      <PageHeader
        title="域名"
        actions={
          <>
            <Button icon={<KeyRound size={14} />} onClick={() => setProvListOpen(true)}>
              DNS 账号
            </Button>
            <Button type="primary" icon={<Plus size={14} />} onClick={openCreateModal} disabled={servers.length === 0}>
              新增解析
            </Button>
          </>
        }
      />

      <RequestState loading={loading} error={error} hasData={records.length > 0 || providers.length > 0} onRetry={() => void loadAll()}>
        <Table<DDNSRecord>
          rowKey="id"
          dataSource={records}
          locale={{ emptyText: '暂无解析记录' }}
          columns={[
            {
              title: '域名',
              dataIndex: 'domain',
              render: (_: string, rec: DDNSRecord) => (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 3 }}>
                  <div style={{ display: 'flex', alignItems: 'center', gap: 6, flexWrap: 'wrap' }}>
                    <span className="mono" style={{ fontWeight: 500 }}>{rec.domain}</span>
                    {rec.sync_server_address && <span className="ui-tag">主地址</span>}
                    {rec.proxied && <span className="ui-tag">代理</span>}
                  </div>
                  <span className="faint" style={{ fontSize: 12 }}>
                    {rec.provider_name || '—'} · {RECORD_MODE_SHORT[rec.record_mode] || rec.record_mode}
                  </span>
                </div>
              ),
            },
            {
              title: '服务器',
              dataIndex: 'server_name',
              render: (_: string, rec: DDNSRecord) => (
                <Link className="entity-link" to={`/admin/servers/${rec.server_id}`} style={{ display: 'inline-flex', alignItems: 'center', gap: 6 }}>
                  <i className={`app-dot${rec.server_online ? '' : ' is-off'}`} />
                  <span>{rec.server_name || `#${rec.server_id}`}</span>
                </Link>
              ),
            },
            {
              title: '解析 IP',
              dataIndex: 'last_ipv4',
              render: (_: string, rec: DDNSRecord) => {
                const showV4 = rec.record_mode === 'ipv4' || rec.record_mode === 'dual'
                const showV6 = rec.record_mode === 'ipv6' || rec.record_mode === 'dual'
                return (
                  <div className="mono" style={{ display: 'flex', flexDirection: 'column', gap: 2, fontSize: 12 }}>
                    {showV4 && <span>A: {rec.last_ipv4 || rec.server_public_ip || '—'}</span>}
                    {showV6 && <span className="muted">AAAA: {rec.last_ipv6 || rec.server_public_ipv6 || '—'}</span>}
                  </div>
                )
              },
            },
            {
              title: '状态',
              dataIndex: 'status',
              width: 110,
              render: (_: string, rec: DDNSRecord) => {
                if (!rec.enabled || rec.status === 'disabled') return <Status>已停用</Status>
                if (rec.status === 'synced') return <Status tone="ok">已同步</Status>
                if (rec.status === 'error') {
                  return rec.last_error
                    ? <StatusDetail tone="error" label="失败" detail={rec.last_error} />
                    : <Status tone="error">失败</Status>
                }
                return rec.last_error
                  ? <StatusDetail tone="warn" label="待同步" detail={rec.last_error} />
                  : <Status tone="warn">待同步</Status>
              },
            },
            {
              title: '上次同步',
              dataIndex: 'last_synced_at',
              width: 120,
              render: (v: string | null | undefined) => (
                <span className="muted" title={v ? formatDateTime(v) : undefined}>
                  {v ? formatMonthDayHM(v) : '—'}
                </span>
              ),
            },
            {
              title: '操作',
              key: 'actions',
              align: 'right',
              width: 160,
              render: (_: unknown, rec: DDNSRecord) => (
                <div className="ui-row-actions">
                  <Switch
                    size="small"
                    checked={rec.enabled}
                    aria-label={`启用 ${rec.domain}`}
                    onChange={(checked) => void toggleRecordEnabled(rec, checked)}
                  />
                  <Tooltip title="立即同步">
                    <Button
                      size="small"
                      type="text"
                      icon={<RefreshCw size={14} />}
                      loading={syncingID === rec.id}
                      aria-label={`同步 ${rec.domain}`}
                      onClick={() => void doSyncNow(rec)}
                    />
                  </Tooltip>
                  <Tooltip title="编辑">
                    <Button
                      size="small"
                      type="text"
                      icon={<Pencil size={14} />}
                      aria-label={`编辑 ${rec.domain}`}
                      onClick={() => openEditRecord(rec)}
                    />
                  </Tooltip>
                  <Tooltip title="删除">
                    <Button
                      size="small"
                      type="text"
                      icon={<Trash2 size={14} />}
                      aria-label={`删除 ${rec.domain}`}
                      onClick={() => { setDeletingRec(rec); setDeleteRemote(false) }}
                    />
                  </Tooltip>
                </div>
              ),
            },
          ]}
        />
      </RequestState>

      {/* Provider Manager Modal */}
      <Modal
        title="DNS 账号"
        width={MODAL_MD}
        open={provListOpen}
        onCancel={() => setProvListOpen(false)}
        footer={
          <>
            <Button onClick={() => setProvListOpen(false)}>关闭</Button>
            <Button type="primary" icon={<Plus size={14} />} onClick={openCreateProvider}>新增账号</Button>
          </>
        }
      >
        <Table<DDNSProvider>
          rowKey="id"
          size="small"
          dataSource={providers}
          locale={{ emptyText: '暂无 DNS 账号' }}
          columns={[
            {
              title: '名称',
              dataIndex: 'name',
              render: (name: string) => <span style={{ fontWeight: 500 }}>{name}</span>,
            },
            {
              title: '服务商',
              dataIndex: 'type',
              render: (t: DDNSProviderType) => <span className="ui-tag">{PROVIDER_LABELS[t] || t}</span>,
            },
            {
              title: '凭据',
              dataIndex: 'credential_hint',
              render: (h: string) => <span className="mono muted">{h || '—'}</span>,
            },
            {
              title: '解析数',
              dataIndex: 'record_count',
              align: 'right',
              width: 72,
              render: (n: number) => <span className="mono">{n}</span>,
            },
            {
              title: '操作',
              key: 'actions',
              align: 'right',
              width: 132,
              render: (_: unknown, p: DDNSProvider) => (
                <div className="ui-row-actions">
                  <Button size="small" type="text" loading={testingID === p.id} onClick={() => void testSavedProvider(p)}>
                    测试
                  </Button>
                  <Button size="small" type="text" icon={<Pencil size={14} />} aria-label={`编辑 ${p.name}`} onClick={() => openEditProvider(p)} />
                  <Button size="small" type="text" icon={<Trash2 size={14} />} aria-label={`删除 ${p.name}`} onClick={() => removeProvider(p)} />
                </div>
              ),
            },
          ]}
        />
      </Modal>

      {/* Provider Form Modal */}
      <Modal
        title={editingProv ? `编辑 ${editingProv.name}` : '新增 DNS 账号'}
        width={MODAL_SM}
        open={provModalOpen}
        onCancel={() => setProvModalOpen(false)}
        footer={
          <>
            <Button onClick={testProviderForm} loading={provTesting}>测试连接</Button>
            <Button onClick={() => setProvModalOpen(false)}>取消</Button>
            <Button type="primary" loading={provSaving} onClick={() => void submitProvider()}>保存</Button>
          </>
        }
      >
        <Form form={provForm} layout="vertical" onFinish={submitProvider}>
          <Form.Item name="name" label="名称" rules={[{ required: true, message: '请输入账号名称' }]}>
            <Input />
          </Form.Item>
          <Form.Item name="type" label="服务商" rules={[{ required: true }]}>
            <Select options={PROVIDER_OPTIONS} disabled={!!editingProv} />
          </Form.Item>

          {watchedProvType === 'cloudflare' && (
            <Form.Item
              name="api_token"
              label="API Token"
              rules={editingProv ? [] : [{ required: true, message: '请输入 API Token' }]}
            >
              <Input.Password />
            </Form.Item>
          )}

          {watchedProvType === 'dnspod' && (
            <>
              <Form.Item name="secret_id" label="SecretId" rules={editingProv ? [] : [{ required: true }]}>
                <Input />
              </Form.Item>
              <Form.Item name="secret_key" label="SecretKey" rules={editingProv ? [] : [{ required: true }]}>
                <Input.Password />
              </Form.Item>
            </>
          )}

          {watchedProvType === 'aliyun' && (
            <>
              <Form.Item name="access_key_id" label="AccessKey ID" rules={editingProv ? [] : [{ required: true }]}>
                <Input />
              </Form.Item>
              <Form.Item name="access_key_secret" label="AccessKey Secret" rules={editingProv ? [] : [{ required: true }]}>
                <Input.Password />
              </Form.Item>
            </>
          )}

          {watchedProvType === 'huaweicloud' && (
            <>
              <Form.Item name="access_key" label="Access Key (AK)" rules={editingProv ? [] : [{ required: true }]}>
                <Input />
              </Form.Item>
              <Form.Item name="secret" label="Secret Key (SK)" rules={editingProv ? [] : [{ required: true }]}>
                <Input.Password />
              </Form.Item>
              <Form.Item name="region" label="区域">
                <Input />
              </Form.Item>
            </>
          )}
        </Form>
      </Modal>

      {/* Unified Create Modal — fixed 4-row direct server list */}
      <Modal
        title="新增解析"
        width={MODAL_MD}
        open={createOpen}
        onCancel={() => setCreateOpen(false)}
        onOk={() => void submitCreate()}
        confirmLoading={createSaving}
        okText="保存"
        okButtonProps={{ disabled: selectedCount === 0 }}
        cancelText="取消"
      >
        <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
          <div style={{ display: 'grid', gridTemplateColumns: 'repeat(2, minmax(0, 1fr))', gap: '12px 16px' }}>
            <div>
              <div style={{ fontSize: 13, fontWeight: 500, color: 'var(--console-muted)', marginBottom: 6 }}>DNS 账号</div>
              <Select
                style={{ width: '100%' }}
                value={createProviderID}
                options={providers.map((p) => ({ value: p.id, label: providerOptionLabel(p) }))}
                onChange={(pid) => {
                  setCreateProviderID(pid)
                  setCreateZones([])
                  setCreateZone('')
                  void fetchZonesForCreate(pid)
                }}
              />
            </div>
            <div>
              <div style={{ fontSize: 13, fontWeight: 500, color: 'var(--console-muted)', marginBottom: 6 }}>主域名</div>
              {createZones.length > 0 ? (
                <Select
                  style={{ width: '100%' }}
                  value={createZone || undefined}
                  options={createZones.map((z) => ({ value: z.name, label: z.name }))}
                  onChange={(z) => setCreateZone(z)}
                />
              ) : (
                <Input value={createZone} onChange={(e) => setCreateZone(e.target.value)} />
              )}
            </div>
            <div>
              <div style={{ fontSize: 13, fontWeight: 500, color: 'var(--console-muted)', marginBottom: 6 }}>记录类型</div>
              <Select style={{ width: '100%' }} value={createMode} options={RECORD_MODE_OPTIONS} onChange={(v) => setCreateMode(v as DDNSRecordMode)} />
            </div>
            <div>
              <div style={{ fontSize: 13, fontWeight: 500, color: 'var(--console-muted)', marginBottom: 6 }}>TTL</div>
              <Select
                style={{ width: '100%' }}
                value={createTTL}
                options={TTL_OPTIONS}
                onChange={(v) => setCreateTTL(Number(v || 0))}
              />
            </div>
          </div>

          <div>
            <div style={{ display: 'flex', alignItems: 'center', justifyContent: 'space-between', marginBottom: 6 }}>
              <span style={{ fontSize: 13, fontWeight: 500, color: 'var(--console-muted)' }}>服务器</span>
              <button
                type="button"
                onClick={() => {
                  const nextVal = !allSelected
                  const next: Record<number, boolean> = {}
                  sortedCreateServers.forEach((s) => { next[s.id] = nextVal })
                  setCreateSelected(next)
                }}
                style={{
                  border: 0,
                  background: 'none',
                  padding: '2px 4px',
                  fontSize: 12.5,
                  color: 'var(--console-muted)',
                  cursor: 'pointer',
                }}
              >
                {allSelected ? '取消全选' : '全选'}
              </button>
            </div>

            {/* Fixed-height (4 rows) server list — zero modal height shift */}
            <div
              style={{
                height: 168,
                overflowY: 'auto',
                overscrollBehavior: 'contain',
                border: '1px solid var(--console-border)',
                borderRadius: 'var(--app-radius-pop)',
                background: 'var(--console-surface)',
                padding: 8,
                display: 'flex',
                flexDirection: 'column',
                gap: 8,
                boxSizing: 'border-box',
              }}
            >
              {sortedCreateServers.map((s) => {
                const checked = !!createSelected[s.id]
                const isBound = boundServerIDs.has(s.id)
                return (
                  <div
                    key={s.id}
                    style={{
                      display: 'grid',
                      gridTemplateColumns: '18px 140px minmax(0, 1fr)',
                      alignItems: 'center',
                      gap: 8,
                      height: 32,
                      flexShrink: 0,
                    }}
                  >
                    <Checkbox
                      checked={checked}
                      onChange={(e) => setCreateSelected((prev) => ({ ...prev, [s.id]: !!e.target.checked }))}
                    />
                    <span
                      onClick={() => setCreateSelected((prev) => ({ ...prev, [s.id]: !prev[s.id] }))}
                      style={{ display: 'inline-flex', alignItems: 'center', gap: 6, minWidth: 0, cursor: 'pointer' }}
                    >
                      <i className={`app-dot${s.online ? '' : ' is-off'}`} />
                      <span
                        style={{
                          fontSize: 13,
                          fontWeight: 500,
                          color: checked ? 'var(--console-ink)' : 'var(--console-muted)',
                          overflow: 'hidden',
                          textOverflow: 'ellipsis',
                          whiteSpace: 'nowrap',
                        }}
                      >
                        {s.name}
                      </span>
                      {isBound && <span className="ui-tag" style={{ height: 18, padding: '0 5px', fontSize: 11 }}>已绑</span>}
                    </span>
                    <div
                      style={{
                        display: 'flex',
                        alignItems: 'center',
                        height: 32,
                        border: `1px solid ${checked ? 'var(--console-border-strong)' : 'var(--console-border)'}`,
                        borderRadius: 'var(--app-radius-control)',
                        background: checked ? 'var(--console-container)' : 'transparent',
                        opacity: checked ? 1 : 0.55,
                        overflow: 'hidden',
                        transition: 'opacity 120ms ease, border-color 120ms ease',
                      }}
                    >
                      <input
                        type="text"
                        value={createSubs[s.id] ?? ''}
                        disabled={!checked}
                        onChange={(e) => setCreateSubs((prev) => ({ ...prev, [s.id]: e.target.value }))}
                        aria-label={`${s.name} 子域前缀`}
                        style={{
                          flex: 1,
                          minWidth: 0,
                          height: '100%',
                          padding: '0 9px',
                          border: 0,
                          outline: 'none',
                          background: 'transparent',
                          color: 'var(--console-ink)',
                          fontFamily: 'var(--app-mono)',
                          fontSize: 12.5,
                        }}
                      />
                      {createZone && (
                        <span
                          className="mono muted"
                          style={{
                            display: 'inline-flex',
                            alignItems: 'center',
                            height: '100%',
                            padding: '0 8px',
                            borderLeft: '1px solid var(--console-border)',
                            background: 'var(--console-surface)',
                            fontSize: 12,
                            whiteSpace: 'nowrap',
                          }}
                        >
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
      </Modal>

      {/* Edit Single Record Modal */}
      <Modal
        title={editingRec ? `编辑 ${editingRec.domain}` : '编辑解析'}
        width={MODAL_SM}
        open={editModalOpen}
        onCancel={() => setEditModalOpen(false)}
        onOk={() => void submitEditRecord()}
        confirmLoading={editSaving}
        okText="保存"
        cancelText="取消"
      >
        <Form form={editForm} layout="vertical" onFinish={submitEditRecord}>
          <Form.Item name="server_id" label="服务器" rules={[{ required: true, message: '请选择服务器' }]}>
            <Select
              options={servers.map((s) => ({
                value: s.id,
                label: `${s.name}${s.public_ip ? ` (${s.public_ip})` : ''}`,
              }))}
            />
          </Form.Item>

          <Form.Item name="provider_id" label="DNS 账号" rules={[{ required: true, message: '请选择 DNS 账号' }]}>
            <Select
              options={providers.map((p) => ({ value: p.id, label: providerOptionLabel(p) }))}
              onChange={(pid) => {
                editForm.setFieldValue('zone', '')
                setEditZones([])
                void fetchZonesForEdit(pid)
              }}
            />
          </Form.Item>

          <Form.Item
            name="zone"
            label="主域名"
            rules={[{ required: true, message: '请选择或输入主域名' }]}
          >
            {editZones.length > 0 ? (
              <Select options={editZones.map((z) => ({ value: z.name, label: z.name }))} />
            ) : (
              <Input />
            )}
          </Form.Item>

          <Form.Item name="sub" label="子域前缀" rules={[{ required: true, message: '请输入子域前缀' }]}>
            <Input />
          </Form.Item>
          {editPreviewDomain && (
            <div className="mono muted" style={{ fontSize: 12, marginTop: -10, marginBottom: 14 }}>
              {editPreviewDomain}
            </div>
          )}

          <Form.Item name="record_mode" label="记录类型" rules={[{ required: true }]}>
            <Select options={RECORD_MODE_OPTIONS} />
          </Form.Item>

          <Form.Item name="ttl" label="TTL">
            <Select options={TTL_OPTIONS} />
          </Form.Item>

          {editProvider?.type === 'cloudflare' && (
            <Form.Item name="proxied" label="Cloudflare 代理" valuePropName="checked">
              <Switch />
            </Form.Item>
          )}

          <Form.Item name="sync_server_address" label="设为服务器连接域名" valuePropName="checked">
            <Switch />
          </Form.Item>
        </Form>
      </Modal>

      {/* Delete Record Confirmation Modal */}
      <Modal
        title={deletingRec ? `删除 ${deletingRec.domain}？` : ''}
        width={MODAL_SM}
        open={!!deletingRec}
        onCancel={() => { setDeletingRec(null); setDeleteRemote(false) }}
        onOk={() => void confirmDeleteRecord()}
        confirmLoading={deleting}
        okText="删除"
        okButtonProps={{ danger: true }}
        cancelText="取消"
      >
        <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          <div>将移除该条 DDNS 绑定记录，默认保留云端 DNS 解析。</div>
          <label style={{ display: 'inline-flex', alignItems: 'center', gap: 8, cursor: 'pointer' }}>
            <Checkbox checked={deleteRemote} onChange={(e) => setDeleteRemote(!!e.target.checked)} />
            <span>同时删除云端 DNS 解析记录</span>
          </label>
        </div>
      </Modal>
    </div>
  )
}
