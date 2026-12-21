import { useCallback, useEffect, useRef, useState } from 'react'
import { Alert, Button, Form, Input, InputNumber, Modal, Segmented, Select, Switch, Typography, message } from '../../components/kit'
import { ArrowLeftRight, Check, Copy, Eye, Pencil, Plus, Trash2, X } from 'lucide-react'
import { QRCodeSVG } from 'qrcode.react'
import {
  createUserForward, createUserOutbound, deleteUserForward, deleteUserOutbound, errMsg, getMe,
  getUserForwards, getUserInbounds, getUserNodes, getUserOutbounds, importUserOutbound, isCanceledRequest,
  previewUserOutbound, renameUserNode, resetSub,
} from '../../lib/api'
import type { OutboundBody, SubscriptionSyncResult, UserForward, UserInboundOption, UserNode, UserPrivateOutbound } from '../../lib/api'
import type { OutboundType } from '../../lib/types'
import { buildOutboundBody } from '../../lib/outboundForm'
import { OUTBOUND_PROTOCOL_TYPES } from '../../lib/protocols'
import { formatHostPort } from '../../lib/nodeAddress'
import { copyToClipboard, SHADOWSOCKS_METHODS } from '../../lib/util'
import { SubscriptionLinks } from './SubscriptionLinks'
import { SubscriptionSyncStatus } from './SubscriptionSyncStatus'
import { useAuth } from '../../lib/store'
import { RequestState } from '../../components/RequestState'
import { Section } from '../../components/kit/Page'
import '../../styles/forms.css'
import '../../styles/settings-user.css'
import { MODAL_MD, MODAL_SM } from '../../components/kit/modal'
import { showConfigApplyResult } from '../../lib/configApply'

const userNodeKey = (node: UserNode) => node.id || `${node.type}:${node.name}:${node.server}:${node.port}`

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
  const [importOpen, setImportOpen] = useState(false)
  const [importMode, setImportMode] = useState<'link' | 'manual'>('link')
  const [importForm] = Form.useForm<Record<string, any>>()
  const [importing, setImporting] = useState(false)
  const [parsingUri, setParsingUri] = useState(false)
  const [uriPreview, setUriPreview] = useState<OutboundBody | null>(null)
  const [uriParseError, setUriParseError] = useState('')
  const [manualDirty, setManualDirty] = useState(false)
  const [forwardOpen, setForwardOpen] = useState(false)
  const [forwardTarget, setForwardTarget] = useState<{ server_id: number; inbound_id?: number; inbound_tag: string; label: string } | null>(null)
  const [forwardForm] = Form.useForm<{ inbound?: number; outbound: number }>()
  const [forwarding, setForwarding] = useState(false)
  const [actionID, setActionID] = useState<number | null>(null)
  const [outboundActionID, setOutboundActionID] = useState<number | null>(null)
  const [renameTarget, setRenameTarget] = useState<{ id: string; name: string; isLanding?: boolean } | null>(null)
  const [renameValue, setRenameValue] = useState('')
  const [renaming, setRenaming] = useState(false)
  const mounted = useRef(false)
  const importLock = useRef(false)
  const forwardLock = useRef(false)
  const uriPreviewAbortRef = useRef<AbortController | null>(null)
  const watchedImportUri = Form.useWatch('value', importForm)
  const watchedIsSubscription = isSubscriptionURL(String(watchedImportUri || ''))
  const watchedManualType = (Form.useWatch('type', importForm) || 'snell') as OutboundType
  const watchedManualTlsMode = Form.useWatch('tls_mode', importForm) || 'none'
  const watchedManualTls = Form.useWatch('tls', importForm)
  const watchedSnellVer = Form.useWatch('snell_version', importForm) ?? 4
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

  const doReset = () => Modal.confirm({
    title: '重置订阅链接？',
    content: '旧链接将立即失效，并更换你在多用户节点上的连接凭证。旧节点配置在同步后失效；离线节点将在重连后同步，请更新客户端订阅。',
    okText: '重置', okButtonProps: { danger: true }, cancelText: '取消',
    onOk: async () => {
      const result = await resetSub()
      if (!mounted.current) return
      setSubUrl(result.subscription_url)
      setResetSync(result.sync)
      setSelectedNode(null)
      nodeRequest.setData([])
      load()
      message.success('订阅链接已重置，请更新客户端订阅')
    },
  })

  const openImportModal = () => {
    uriPreviewAbortRef.current?.abort()
    importForm.resetFields()
    importForm.setFieldsValue({ type: 'snell', tls_mode: 'none', snell_version: 4, snell_obfs_mode: 'none', method: SHADOWSOCKS_METHODS[0] })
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
    const uri = String(importForm.getFieldValue('value') || '').trim()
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
      importForm.setFieldValue('tag', preview.tag)
    } catch (cause) {
      if (!controller.signal.aborted && mounted.current) setUriParseError(errMsg(cause))
    } finally {
      if (!controller.signal.aborted && mounted.current) setParsingUri(false)
    }
  }

  const submitImport = async () => {
    if (importLock.current) return
    importLock.current = true
    setImporting(true)
    try {
      const values = await importForm.validateFields()
      if (!mounted.current) return
      if (importMode === 'manual') {
        const built = buildOutboundBody(null, values as Record<string, any> & { type: OutboundType })
        await createUserOutbound({
          tag: String(values.tag || '').trim(),
          type: built.type,
          settings: built.settings,
        })
      } else {
        const raw = String(values.value || '').trim()
        if (isSubscriptionURL(raw)) {
          await importUserOutbound({ url: raw })
        } else {
          const tag = String(values.tag || '').trim()
          await importUserOutbound(uriPreview && tag ? { uri: raw, tag } : { uri: raw })
        }
      }
      if (!mounted.current) return
      setImportOpen(false)
      setUriPreview(null)
      setUriParseError('')
      setManualDirty(false)
      importForm.resetFields()
      outboundRequest.reload()
      message.success('已添加落地节点')
    } catch (cause: any) {
      if (mounted.current && !cause?.errorFields) message.error(errMsg(cause))
    } finally {
      importLock.current = false
      if (mounted.current) setImporting(false)
    }
  }

  const openForwardModal = (entry?: { server_id: number; inbound_id?: number; inbound_tag: string; label: string }) => {
    forwardForm.resetFields()
    if (entry) {
      setForwardTarget(entry)
      if (entry.inbound_id) forwardForm.setFieldValue('inbound', entry.inbound_id)
    } else {
      setForwardTarget(null)
    }
    setForwardOpen(true)
  }

  const submitForward = async () => {
    if (forwardLock.current) return
    forwardLock.current = true
    setForwarding(true)
    try {
      const values = await forwardForm.validateFields()
      const targetServerID = forwardTarget?.server_id ?? inbounds.find((item) => item.id === values.inbound && item.multi_user)?.server_id
      const targetInboundTag = forwardTarget?.inbound_tag ?? inbounds.find((item) => item.id === values.inbound && item.multi_user)?.tag
      if (!targetServerID || !targetInboundTag || !outbounds.some((item) => item.id === values.outbound)) throw new Error('请选择有效的入口节点和落地节点')
      if (!mounted.current) return
      const result = await createUserForward({
        inbound_server_id: targetServerID,
        inbound_tag: targetInboundTag,
        outbound_id: values.outbound,
      })
      if (!mounted.current) return
      setForwardOpen(false)
      setForwardTarget(null)
      load()
      showConfigApplyResult(result)
    } catch (cause: any) {
      if (mounted.current && !cause?.errorFields) message.error(errMsg(cause))
    } finally {
      forwardLock.current = false
      if (mounted.current) setForwarding(false)
    }
  }

  const removeForward = (row: UserForward) => Modal.confirm({
    title: '删除转发', content: `确认删除「${row.inbound_tag} → ${row.outbound_tag}」？`, okText: '删除', okButtonProps: { danger: true },
    onOk: async () => {
      setActionID(row.id)
      try {
        const result = await deleteUserForward(row.id)
        if (!mounted.current) return
        load()
        showConfigApplyResult(result)
      } finally { if (mounted.current) setActionID(null) }
    },
  })

  const removeOutbound = (row: UserPrivateOutbound) => Modal.confirm({
    title: '删除落地节点', content: `确认删除「${row.tag}」？`, okText: '删除', okButtonProps: { danger: true },
    onOk: async () => {
      setOutboundActionID(row.id)
      try {
        await deleteUserOutbound(row.id)
        if (!mounted.current) return
        outboundRequest.reload()
        message.success('已删除落地节点')
      } finally { if (mounted.current) setOutboundActionID(null) }
    },
  })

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
    } catch (cause: any) {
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

  return (
    <RequestState loading={me.loading} error={me.error} hasData onRetry={me.reload}>
      <div className="sub-page">
        <Section title="订阅链接" actions={<Button size="small" onClick={doReset}>重置链接</Button>}><SubscriptionLinks url={subUrl} /><SubscriptionSyncStatus key={subUrl} initial={resetSync} /></Section>
        <Section
          title="节点列表"
          actions={forwardingEnabled ? <Button size="small" onClick={openImportModal}>导入节点</Button> : undefined}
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
                                    <Button size="small" type="text" icon={<Check className="size-3" />} loading={renaming} aria-label="保存节点名称" onClick={() => void submitRename()} />
                                    <Button size="small" type="text" icon={<X className="size-3" />} disabled={renaming} aria-label="取消重命名" onClick={cancelInlineRename} />
                                  </>
                                ) : (
                                  <>
                                    {n.id && (
                                      <Button
                                        size="small"
                                        type="text"
                                        icon={<Pencil className="size-3" />}
                                        aria-label={`重命名 ${n.name}`}
                                        onClick={() => startInlineRename({ id: n.id!, name: n.name })}
                                      />
                                    )}
                                    {entry && (
                                      <Button
                                        size="small"
                                        type="text"
                                        icon={<ArrowLeftRight className="size-3" />}
                                        aria-label={`转发 ${n.name}`}
                                        onClick={() => openForwardModal(entry)}
                                      />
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
                                size="small"
                                type="text"
                                icon={<Eye className="size-3.5" />}
                                aria-label={`查看配置 ${n.name}`}
                                onClick={() => setSelectedNode(n)}
                              />
                              <Button
                                size="small"
                                type="text"
                                icon={<Copy className="size-3.5" />}
                                disabled={!n.link}
                                aria-label={`复制链接 ${n.name}`}
                                onClick={() => { if (n.link) void copyNodeLink(n.link) }}
                              />
                            </span>
                          </td>
                          <td className="is-center">
                            <span className="sub-table-ops">
                              {n.kind === 'forward' && n.forward_id && (
                                <Button
                                  size="small"
                                  type="text"
                                  icon={<Trash2 className="size-3.5" />}
                                  loading={actionID === n.forward_id}
                                  aria-label={`删除转发 ${n.name}`}
                                  onClick={() => removeForward(linkedForward ?? {
                                    id: n.forward_id!,
                                    server_id: n.server_id || 0,
                                    server_name: '',
                                    inbound_tag: n.inbound_tag || n.name,
                                    outbound_id: 0,
                                    outbound_tag: n.outbound_tag || '',
                                    node_name: n.name,
                                    remark: '',
                                    enabled: true,
                                  })}
                                />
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
                                    <Button size="small" type="text" icon={<Check className="size-3" />} loading={renaming} aria-label="保存节点名称" onClick={() => void submitRename()} />
                                    <Button size="small" type="text" icon={<X className="size-3" />} disabled={renaming} aria-label="取消重命名" onClick={cancelInlineRename} />
                                  </>
                                ) : (
                                  <Button
                                    size="small"
                                    type="text"
                                    icon={<Pencil className="size-3" />}
                                    aria-label={`重命名 ${outbound.tag}`}
                                    onClick={() => startInlineRename({ id: `landing:${outbound.id}`, name: outbound.tag, isLanding: true })}
                                  />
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
                                size="small"
                                type="text"
                                icon={<Eye className="size-3.5" />}
                                aria-label={`查看配置 ${outbound.tag}`}
                                onClick={() => setSelectedNode(detailNode)}
                              />
                              <Button
                                size="small"
                                type="text"
                                icon={<Copy className="size-3.5" />}
                                disabled={!outbound.link}
                                aria-label={`复制链接 ${outbound.tag}`}
                                onClick={() => { if (outbound.link) void copyNodeLink(outbound.link) }}
                              />
                            </span>
                          </td>
                          <td className="is-center">
                            <span className="sub-table-ops">
                              <Button
                                size="small"
                                type="text"
                                icon={<Trash2 className="size-3.5" />}
                                loading={outboundActionID === outbound.id}
                                aria-label={`删除落地 ${outbound.tag}`}
                                onClick={() => removeOutbound(outbound)}
                              />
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
        <Modal
          title="导入节点"
          width={MODAL_MD}
          open={importOpen}
          onCancel={closeImportModal}
          onOk={submitImport}
          confirmLoading={importing}
          maskClosable={!importing && !(uriPreview || (importMode === 'manual' && manualDirty))}
          okText={importMode === 'manual' ? '保存' : '导入'}
        >
          <Form form={importForm} className="sub-form" onFinish={submitImport} onChange={() => { if (importMode === 'manual') setManualDirty(true) }} onInput={() => { if (importMode === 'manual') setManualDirty(true) }}>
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
                setImportMode(mode)
              }}
            />
            {importMode === 'manual' ? (
              <div className="fm-grid" style={{ paddingTop: 12 }}>
                <Form.Item name="tag" label="出站标签" rules={[{ required: true, whitespace: true, message: '请输入出站标签' }]}>
                  <Input aria-label="出站标签" disabled={importing} />
                </Form.Item>
                <Form.Item name="type" label="协议" rules={[{ required: true, message: '请选择协议' }]}>
                  <Select aria-label="协议" disabled={importing} options={OUTBOUND_PROTOCOL_TYPES.map((t) => ({ value: t, label: t }))} />
                </Form.Item>
                <Form.Item name="server" label="服务器地址" rules={[{ required: true, whitespace: true, message: '请输入服务器地址' }]}>
                  <Input aria-label="服务器地址" className="mono" disabled={importing} />
                </Form.Item>
                <Form.Item name="server_port" label="端口" rules={[{ required: true, message: '请输入端口' }]}>
                  <InputNumber aria-label="端口" min={1} max={65535} precision={0} disabled={importing} className="w-full mono" />
                </Form.Item>
                {(watchedManualType === 'vless' || watchedManualType === 'vmess' || watchedManualType === 'tuic') && (
                  <Form.Item name="uuid" label="UUID" className="fm-full" rules={[{ required: true, whitespace: true, message: '请输入 UUID' }]}>
                    <Input aria-label="UUID" className="mono" disabled={importing} />
                  </Form.Item>
                )}
                {watchedManualType === 'shadowsocks' && (
                  <>
                    <Form.Item name="method" label="加密方式" rules={[{ required: true, message: '请选择加密方式' }]}>
                      <Select aria-label="加密方式" disabled={importing} options={SHADOWSOCKS_METHODS.map((m) => ({ value: m, label: m }))} />
                    </Form.Item>
                    <Form.Item name="ss_psk" label="密码" rules={[{ required: true, whitespace: true, message: '请输入密码' }]}>
                      <Input aria-label="密码" className="mono" disabled={importing} />
                    </Form.Item>
                  </>
                )}
                {(watchedManualType === 'socks' || watchedManualType === 'http') && (
                  <>
                    <Form.Item name="username" label="用户名">
                      <Input aria-label="用户名" disabled={importing} />
                    </Form.Item>
                    <Form.Item name="password" label="密码">
                      <Input aria-label="密码" disabled={importing} />
                    </Form.Item>
                  </>
                )}
                {(watchedManualType === 'trojan' || watchedManualType === 'hysteria2' || watchedManualType === 'tuic' || watchedManualType === 'anytls' || watchedManualType === 'snell') && (
                  <Form.Item name="password" label={watchedManualType === 'snell' ? 'PSK' : '密码'} className="fm-full" rules={[{ required: true, whitespace: true, message: '请输入密码或 PSK' }]}>
                    <Input aria-label={watchedManualType === 'snell' ? 'PSK' : '密码'} className="mono" disabled={importing} />
                  </Form.Item>
                )}
                {watchedManualType === 'snell' && (
                  <>
                    <Form.Item name="snell_version" label="版本">
                      <Select aria-label="版本" disabled={importing} options={[{ value: 4, label: 'v4' }, { value: 6, label: 'v6' }]} />
                    </Form.Item>
                    {watchedSnellVer === 4 && (
                      <Form.Item name="snell_obfs_mode" label="混淆">
                        <Select aria-label="混淆" disabled={importing} options={[{ value: 'none', label: '无' }, { value: 'http', label: 'http' }, { value: 'tls', label: 'tls' }]} />
                      </Form.Item>
                    )}
                  </>
                )}
                {watchedManualType === 'vless' && (
                  <>
                    <Form.Item name="tls_mode" label="TLS 模式">
                      <Select
                        aria-label="TLS 模式"
                        disabled={importing}
                        options={[
                          { value: 'none', label: '不使用 TLS' },
                          { value: 'tls', label: 'TLS' },
                          { value: 'reality', label: 'REALITY' },
                        ]}
                      />
                    </Form.Item>
                    {watchedManualTlsMode === 'tls' && (
                      <Form.Item name="sni" label="SNI">
                        <Input aria-label="SNI" className="mono" disabled={importing} />
                      </Form.Item>
                    )}
                    {watchedManualTlsMode === 'reality' && (
                      <>
                        <Form.Item name="reality_server_name" label="SNI" rules={[{ required: true, whitespace: true, message: '请输入 REALITY SNI' }]}>
                          <Input aria-label="SNI" className="mono" disabled={importing} />
                        </Form.Item>
                        <Form.Item name="reality_public_key" label="公钥" className="fm-full" rules={[{ required: true, whitespace: true, message: '请输入 REALITY 公钥' }]}>
                          <Input aria-label="公钥" className="mono" disabled={importing} />
                        </Form.Item>
                      </>
                    )}
                  </>
                )}
                {(watchedManualType === 'vmess' || watchedManualType === 'trojan' || watchedManualType === 'hysteria2' || watchedManualType === 'tuic' || watchedManualType === 'anytls' || watchedManualType === 'http') && (
                  <>
                    {watchedManualType !== 'trojan' && watchedManualType !== 'hysteria2' && watchedManualType !== 'tuic' && watchedManualType !== 'anytls' && (
                      <Form.Item name="tls" label="启用 TLS" valuePropName="checked" className="fm-switch">
                        <Switch disabled={importing} />
                      </Form.Item>
                    )}
                    {(watchedManualType === 'trojan' || watchedManualType === 'hysteria2' || watchedManualType === 'tuic' || watchedManualType === 'anytls' || watchedManualTls) && (
                      <>
                        <Form.Item name="sni" label="SNI">
                          <Input aria-label="SNI" className="mono" disabled={importing} />
                        </Form.Item>
                        <Form.Item name="insecure" label="跳过证书校验" valuePropName="checked" className="fm-switch">
                          <Switch disabled={importing} />
                        </Form.Item>
                      </>
                    )}
                  </>
                )}
              </div>
            ) : (
              <>
                <Form.Item name="value" label="节点或订阅链接" rules={[{ required: true, whitespace: true, message: '请输入节点链接或订阅地址' }]}>
                  <Input.TextArea
                    autoSize={{ minRows: 3, maxRows: 6 }}
                    className="mono"
                    disabled={importing}
                    onChange={() => {
                      uriPreviewAbortRef.current?.abort()
                      setParsingUri(false)
                      if (uriPreview) {
                        setUriPreview(null)
                        importForm.setFieldValue('tag', '')
                      }
                      if (uriParseError) setUriParseError('')
                    }}
                  />
                </Form.Item>
                {!watchedIsSubscription && (
                  <>
                    <div className="mb-3 flex items-center gap-2">
                      <Button size="small" loading={parsingUri} disabled={importing || !String(watchedImportUri || '').trim()} onClick={() => void parseUriPreview()}>解析链接</Button>
                    </div>
                    {uriParseError && <Alert type="error" showIcon message={uriParseError} style={{ marginBottom: 12 }} />}
                    {uriPreview && (
                      <>
                        <section className="fm-import-preview" style={{ marginBottom: 12 }}>
                          <h3>
                            连接详情 <span className="ui-tag">{uriPreview.type}</span>
                          </h3>
                          <dl className="ui-kv">
                            <div><dt>服务器</dt><dd className="mono">{uriPreview.settings?.server}</dd></div>
                            <div><dt>端口</dt><dd className="mono">{uriPreview.settings?.server_port}</dd></div>
                            <div><dt>安全</dt><dd>{uriPreview.settings?.settings?.tls?.reality?.enabled ? 'REALITY' : uriPreview.settings?.settings?.tls?.enabled ? 'TLS' : '未启用 TLS'}</dd></div>
                          </dl>
                        </section>
                        <Form.Item name="tag" label="出站标签" rules={[{ required: true, whitespace: true, message: '请输入出站标签' }]}>
                          <Input aria-label="出站标签" disabled={importing} />
                        </Form.Item>
                      </>
                    )}
                  </>
                )}
              </>
            )}
          </Form>
        </Modal>
        <Modal title="链式代理" width={MODAL_SM} open={forwardOpen} onCancel={() => { setForwardOpen(false); setForwardTarget(null) }} onOk={submitForward} confirmLoading={forwarding} okText="保存">
          {!forwardTarget && <RequestState loading={inboundRequest.loading} error={inboundRequest.error} hasData={inbounds.length > 0} onRetry={inboundRequest.reload}><span /></RequestState>}
          <RequestState loading={outboundRequest.loading} error={outboundRequest.error} hasData={outbounds.length > 0} onRetry={outboundRequest.reload}><span /></RequestState>
          <Form form={forwardForm} className="sub-form" onFinish={submitForward}>
            {!forwardTarget && (
              <Form.Item name="inbound" label="入口节点" rules={[{ required: true, message: '请选择入口节点' }]}>
                <Select options={forwardInboundOptions.map((item) => ({ value: item.id, label: `${item.server_name} · ${item.tag}` }))} placeholder="选择入口节点" disabled={forwarding || (inboundRequest.loading && !inbounds.length)} />
              </Form.Item>
            )}
            <Form.Item name="outbound" label="落地节点" rules={[{ required: true, message: '请选择落地节点' }]}>
              <Select options={outbounds.map((item) => ({ value: item.id, label: item.tag }))} placeholder={outbounds.length ? '选择落地节点' : '请先导入落地节点'} disabled={forwarding || (outboundRequest.loading && !outbounds.length)} />
            </Form.Item>
            {outbounds.length === 0 && (
              <div className="mb-3">
                <Button size="small" icon={<Plus />} onClick={() => { setForwardOpen(false); openImportModal() }}>导入落地节点</Button>
              </div>
            )}
          </Form>
        </Modal>
        <Modal
          title={selectedNode?.name}
          open={!!selectedNode}
          onCancel={() => setSelectedNode(null)}
          footer={<Button onClick={() => setSelectedNode(null)}>关闭</Button>}
          width={MODAL_MD}
        >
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
                      <dd><Typography.Text className="mono" copyable={{ text: value }}>{value || '—'}</Typography.Text></dd>
                    </div>
                  ))}
                </dl>
              </div>
              {selectedNode.link && (
                <div className="sub-link">
                  <span className="sub-link-text mono">{selectedNode.link}</span>
                  <Typography.Text copyable={{ text: selectedNode.link, tooltips: ['复制链接', '已复制'] }} />
                </div>
              )}
            </div>
          )}
        </Modal>
      </div>
    </RequestState>
  )
}
