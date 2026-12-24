import { useCallback, useEffect, useRef, useState, type DragEvent, type PointerEvent as ReactPointerEvent } from 'react'
import { Button, Dropdown, Form, Grid, Input, Modal, Select, Typography, message } from '../../../components/kit'
import { ChevronDown, Pencil, ChevronsUpDown, Plus, Terminal, Trash2 } from 'lucide-react'
import { Link, useNavigate, useSearchParams } from 'react-router-dom'
import { createServer, deleteServer, errMsg, getOverview, getServer, getServersMeta, isCanceledRequest, startAgentUpdateJob, startSingboxInstallJob, updateServer, updateServerOrder, waitForAgentUpdateJob, waitForSingboxInstallJob } from '../../../lib/api'
import type { Server } from '../../../lib/types'
import { formatBytes } from '../../../lib/util'
import { RequestState } from '../../../components/RequestState'
import { PageHeader, Pills, Stats, Status } from '../../../components/kit/Page'
import { useSSE, type SSEMessage } from '../../../hooks/useSSE'
import { useForegroundInterval } from '../../../hooks/useForegroundInterval'
import { applyServerLiveStatuses, parseServerLiveStatuses } from './liveServerStatus'
import '../../../styles/servers.css'
import { MODAL_MD, MODAL_SM } from '../../../components/kit/modal'
import { InstallSingboxModal } from './ServerDialogs'

const rate = (n: number) => `${formatBytes(n)}/s`

export default function Servers() {
  const nav = useNavigate()
  const [searchParams, setSearchParams] = useSearchParams()
  const screens = Grid.useBreakpoint()
  const isMobile = !screens.md
  const [servers, setServers] = useState<Server[]>([])
  const [latestAgentVer, setLatestAgentVer] = useState<string>('unknown')
  const [loading, setLoading] = useState(false)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [saving, setSaving] = useState(false)
  const [installLoadingID, setInstallLoadingID] = useState<number | null>(null)
  const [updatingAll, setUpdatingAll] = useState(false)
  const [agentBatchProgress, setAgentBatchProgress] = useState<{ completed: number; requested: number } | null>(null)
  const [updatingSingbox, setUpdatingSingbox] = useState(false)
  const [singboxBatchProgress, setSingboxBatchProgress] = useState<{ completed: number; requested: number } | null>(null)
  const [singboxModalOpen, setSingboxModalOpen] = useState(false)
  const [open, setOpen] = useState(false)
  const [editing, setEditing] = useState<Server | null>(null)
  const [sorting, setSorting] = useState(false)
  const [draggingID, setDraggingID] = useState<number | null>(null)
  const [dropTarget, setDropTarget] = useState<{ id: number; after: boolean } | null>(null)
  const [sortAnnouncement, setSortAnnouncement] = useState('')
  const [usersTotal, setUsersTotal] = useState<number | null>(null)
  const [todayTraffic, setTodayTraffic] = useState<number | null>(null)
  const [filter, setFilter] = useState('all')
  const pointerDragRef = useRef<{ id: number; pointerId: number } | null>(null)
  const pointerDropRef = useRef<{ id: number; after: boolean } | null>(null)
  const loadRef = useRef<{ generation: number; controller: AbortController | null }>({ generation: 0, controller: null })
  const [form] = Form.useForm()
  const submitLock = useRef(false)
  const [singboxForm] = Form.useForm()

  // PWA shortcuts land here with ?view=traffic|logs. There is no single server
  // selected yet, so remember the view and forward it when the user opens one.
  const pendingView = searchParams.get('view')
  const openServer = (server: Server) => {
    setSearchParams({}, { replace: true })
    nav(`/admin/servers/${server.id}${pendingView === 'traffic' || pendingView === 'logs' ? `/${pendingView}` : ''}`)
  }

  const agentBatchAbortRef = useRef<AbortController | null>(null)
  const singboxBatchAbortRef = useRef<AbortController | null>(null)
  useEffect(() => () => {
    agentBatchAbortRef.current?.abort()
    singboxBatchAbortRef.current?.abort()
  }, [])

  const runAgentBatch = async (serverIDs?: number[]) => {
    agentBatchAbortRef.current?.abort()
    const controller = new AbortController()
    agentBatchAbortRef.current = controller
    setUpdatingAll(true)
    setAgentBatchProgress(serverIDs ? { completed: 0, requested: serverIDs.length } : null)
    try {
      const started = await startAgentUpdateJob(serverIDs ? { server_ids: serverIDs } : undefined, controller.signal)
      if (started.requested === 0) {
        message.warning('当前没有在线的服务器')
        return
      }
      setAgentBatchProgress({ completed: started.completed, requested: started.requested })
      const finished = await waitForAgentUpdateJob(started, {
        signal: controller.signal,
        onProgress: (job) => setAgentBatchProgress({ completed: job.completed, requested: job.requested }),
      })
      if (controller.signal.aborted) return
      const failures = finished.results.filter((result) => !result.success)
      if (failures.length === 0) {
        message.success(`Agent 同步完成（${finished.succeeded} 台成功）`)
      } else {
        const failedIDs = failures.map((item) => item.server_id)
        Modal.confirm({
          title: `Agent 同步完成：${finished.succeeded} 台成功，${failures.length} 台失败`,
          width: MODAL_MD,
          okText: `重试失败节点 (${failures.length})`,
          cancelText: '关闭',
          content: (
            <div style={{ maxHeight: 320, overflowY: 'auto' }}>
              {failures.map((result) => (
                <Typography.Paragraph key={result.server_id} style={{ marginBottom: 8 }}>
                  <Typography.Text strong>{result.server_name || `#${result.server_id}`}</Typography.Text>
                  <br />
                  <Typography.Text type="danger">{result.error || '同步失败'}</Typography.Text>
                </Typography.Paragraph>
              ))}
            </div>
          ),
          onOk: () => { void runAgentBatch(failedIDs) },
        })
      }
      load()
    } catch (e) {
      if (isCanceledRequest(e) || controller.signal.aborted) return
      message.error(errMsg(e))
    } finally {
      if (agentBatchAbortRef.current === controller) {
        agentBatchAbortRef.current = null
        setUpdatingAll(false)
        setAgentBatchProgress(null)
      }
    }
  }

  const handleUpdateAllAgents = () => {
    Modal.confirm({
      title: '批量同步 Agent',
      content: '所有在线服务器将同步到当前 Agent 版本。',
      okText: '确认同步',
      onOk: () => { void runAgentBatch() },
    })
  }

  const handleUpdateSingbox = () => {
    setSingboxModalOpen(true)
  }

  const runSingboxBatch = async (serverIDs: number[], options: { channel: string; version: string }) => {
    if (serverIDs.length === 0) {
      message.warning('没有在线节点可更新')
      return
    }
    singboxBatchAbortRef.current?.abort()
    const controller = new AbortController()
    singboxBatchAbortRef.current = controller
    message.info(`已开始向 ${serverIDs.length} 台节点下发 sing-box 更新，完成后会汇总结果`)
    setUpdatingSingbox(true)
    setSingboxBatchProgress({ completed: 0, requested: serverIDs.length })
    try {
      const started = await startSingboxInstallJob({
        server_ids: serverIDs,
        channel: options.channel,
        version: options.version,
        method: 'script',
      }, controller.signal)
      setSingboxBatchProgress({ completed: started.completed, requested: started.requested })
      const finished = await waitForSingboxInstallJob(started, {
        signal: controller.signal,
        onProgress: (job) => setSingboxBatchProgress({ completed: job.completed, requested: job.requested }),
      })
      if (controller.signal.aborted) return
      const failures = finished.results.filter((item) => !item.success)
      if (failures.length === 0) {
        message.success(`sing-box 更新完成（${finished.succeeded} 台成功）`)
      } else {
        const failedIDs = failures.map((item) => item.server_id)
        Modal.confirm({
          title: `sing-box 更新完成：${finished.succeeded} 台成功，${failures.length} 台失败`,
          width: MODAL_MD,
          okText: `重试失败节点 (${failures.length})`,
          cancelText: '关闭',
          content: (
            <ul className="space-y-1 text-sm">
              {failures.map((item) => (
                <li key={item.server_id}><strong>{item.server_name || `#${item.server_id}`}</strong>：{item.error || 'sing-box 更新失败'}</li>
              ))}
            </ul>
          ),
          onOk: () => { void runSingboxBatch(failedIDs, options) },
        })
      }
      load()
    } catch (err) {
      if (isCanceledRequest(err) || controller.signal.aborted) return
      message.error(errMsg(err))
    } finally {
      if (singboxBatchAbortRef.current === controller) {
        singboxBatchAbortRef.current = null
        setUpdatingSingbox(false)
        setSingboxBatchProgress(null)
      }
    }
  }

  const doUpdateSingbox = async () => {
    const values = await singboxForm.validateFields()
    const onlineServers = servers.filter((s) => s.online)
    setSingboxModalOpen(false)
    await runSingboxBatch(onlineServers.map((s) => s.id), {
      channel: values.channel || 'stable',
      version: values.version || '',
    })
  }

  const hasDataRef = useRef(false)
  const load = (quiet = false) => {
    loadRef.current.controller?.abort()
    const controller = new AbortController()
    const generation = ++loadRef.current.generation
    loadRef.current.controller = controller
    if (!quiet || !hasDataRef.current) setLoading(true)
    setLoadError(null)
    getServersMeta(controller.signal)
      .then((res) => {
        if (generation !== loadRef.current.generation) return
        hasDataRef.current = true
        setServers(res.servers)
        if (res.latest_agent_version) {
          setLatestAgentVer(res.latest_agent_version)
        }
      })
      .catch((e) => {
        if (generation === loadRef.current.generation && !controller.signal.aborted && !isCanceledRequest(e)) {
          if (quiet && typeof document !== 'undefined' && document.hidden) return
          setLoadError(errMsg(e))
        }
      })
      .finally(() => {
        if (generation === loadRef.current.generation) {
          loadRef.current.controller = null
          setLoading(false)
        }
      })
    getOverview(controller.signal)
      .then((o) => {
        if (generation === loadRef.current.generation) {
          setUsersTotal(o.users_total)
          if (typeof o.today_traffic_total === 'number') {
            setTodayTraffic(o.today_traffic_total)
          }
        }
      })
      .catch(() => {
        // Only feeds the summary strip; the list does not depend on it.
      })
  }
  const onSSEMessage = useCallback((msg: SSEMessage) => {
    const patches = parseServerLiveStatuses(msg)
    if (patches.length === 0) return
    setServers((prev) => applyServerLiveStatuses(prev, patches))
  }, [])
  useSSE('/api/admin/servers/live', true, onSSEMessage)

  const sortingRef = useRef(sorting)
  sortingRef.current = sorting

  useEffect(() => {
    load()
    return () => {
      loadRef.current.generation++
      loadRef.current.controller?.abort()
    }
  }, [])

  // Live rates, load, memory and online state stream over SSE; keep a slow
  // background sync for user counts, versions and added/removed servers, and
  // immediately refresh when returning to the foreground or coming back online.
  useForegroundInterval(() => {
    if (pointerDragRef.current === null && !sortingRef.current) load(true)
  }, 60000)

  const openCreate = () => {
    setEditing(null)
    form.resetFields()
    setOpen(true)
  }

  const openEdit = (s: Server) => {
    setEditing(s)
    // Reset first so fields the previous target had do not leak in.
    form.resetFields()
    form.setFieldsValue({ name: s.name, address: s.address, remark: s.remark, traffic_reset_day: s.traffic_reset_day ?? 1 })
    setOpen(true)
  }

  const showInstallCommandModal = (installCommand: string) => {
    Modal.success({
      title: '在服务器上以 root 执行',
      width: MODAL_MD,
      content: (
        <div>
          <Typography.Paragraph copyable={{ text: installCommand }} code style={{ whiteSpace: 'pre-wrap', wordBreak: 'break-all' }}>
            {installCommand}
          </Typography.Paragraph>
        </div>
      ),
    })
  }

  const openInstallCommand = async (s: Server) => {
    if (installLoadingID !== null) return
    setInstallLoadingID(s.id)
    try {
      const { install_command } = await getServer(s.id)
      if (!install_command) {
        message.error('暂时无法生成安装命令，请稍后重试')
        return
      }
      showInstallCommandModal(install_command)
    } catch (e) {
      message.error(errMsg(e))
    } finally {
      setInstallLoadingID(null)
    }
  }

  const onSubmit = async () => {
    if (submitLock.current) return
    submitLock.current = true
    setSaving(true)
    try {
      const v = await form.validateFields()
      if (editing) {
        await updateServer(editing.id, v)
        message.success('已保存')
        setOpen(false)
        load()
        return
      }
      const { install_command } = await createServer(v)
      setOpen(false)
      form.resetFields()
      load()
      showInstallCommandModal(install_command)
    } catch (e) {
      if (e && typeof e === 'object' && 'errorFields' in e) return
      message.error(errMsg(e))
    } finally {
      submitLock.current = false
      setSaving(false)
    }
  }

  const onDelete = (s: Server) => {
    Modal.confirm({
      title: '删除服务器',
      okText: '删除',
      okType: 'danger',
      content: `确认从面板移除「${s.name}」？服务器上的程序和配置不受影响。`,
      onOk: async () => {
        await deleteServer(s.id)
        message.success('面板节点已删除')
        load()
      },
    })
  }

  const startDrag = (e: DragEvent<HTMLSpanElement>, s: Server) => {
    setDraggingID(s.id)
    setDropTarget(null)
    e.dataTransfer.effectAllowed = 'move'
    e.dataTransfer.setData('text/plain', String(s.id))
    const row = e.currentTarget.closest<HTMLElement>('.srv-row')
    if (row) e.dataTransfer.setDragImage(row, 24, 24)
  }

  const dropServer = async (targetID: number, after: boolean, sourceIDOverride?: number) => {
    const sourceID = sourceIDOverride ?? draggingID
    setDraggingID(null)
    setDropTarget(null)
    if (sourceID === null || sourceID === targetID) return

    const next = [...servers]
    const sourceIndex = next.findIndex((s) => s.id === sourceID)
    if (sourceIndex < 0) return
    const [moved] = next.splice(sourceIndex, 1)
    let targetIndex = next.findIndex((s) => s.id === targetID)
    if (targetIndex < 0) return
    if (after) targetIndex += 1
    next.splice(targetIndex, 0, moved)

    setSorting(true)
    try {
      await updateServerOrder(next.map((s) => s.id))
      setServers(next)
      const newPosition = next.findIndex((server) => server.id === moved.id) + 1
      setSortAnnouncement(`${moved.name} 已移动到第 ${newPosition} 位`)
      message.success('节点顺序已更新')
    } catch (e) {
      message.error(errMsg(e))
      load()
    } finally {
      setSorting(false)
    }
  }

  const moveServerByKeyboard = (server: Server, direction: -1 | 1) => {
    const index = servers.findIndex((item) => item.id === server.id)
    const target = servers[index + direction]
    if (index < 0 || !target || sorting) return
    void dropServer(target.id, direction > 0, server.id)
  }

  // Rows are stacked vertically: the upper/lower half of a row decides the
  // insertion side; above or below the list snaps to the first/last row.
  const pointerDropTargetAt = (sourceID: number, _clientX: number, clientY: number) => {
    const rows = Array.from(document.querySelectorAll<HTMLElement>('.srv-list .srv-row[data-server-id]'))
      .map((row) => ({ rect: row.getBoundingClientRect(), id: Number(row.dataset.serverId) }))
      .filter((entry) => Number.isFinite(entry.id) && entry.id !== sourceID)
    if (rows.length === 0) return null
    for (const { rect, id } of rows) {
      if (clientY >= rect.top && clientY <= rect.bottom) return { id, after: clientY >= rect.top + rect.height / 2 }
    }
    if (clientY < rows[0].rect.top) return { id: rows[0].id, after: false }
    return { id: rows[rows.length - 1].id, after: true }
  }

  const handlePointerDragStart = (event: ReactPointerEvent<HTMLSpanElement>, server: Server) => {
    if (sorting || (event.pointerType !== 'touch' && event.pointerType !== 'pen')) return
    event.preventDefault()
    event.stopPropagation()
    event.currentTarget.setPointerCapture(event.pointerId)
    pointerDragRef.current = { id: server.id, pointerId: event.pointerId }
    pointerDropRef.current = null
    setDraggingID(server.id)
    setDropTarget(null)
  }

  const handlePointerDragMove = (event: ReactPointerEvent<HTMLSpanElement>) => {
    const drag = pointerDragRef.current
    if (!drag || event.pointerId !== drag.pointerId) return
    event.preventDefault()
    const edgeSize = Math.min(72, window.innerHeight / 5)
    if (event.clientY < edgeSize) window.scrollBy({ top: -12, behavior: 'auto' })
    else if (event.clientY > window.innerHeight - edgeSize) window.scrollBy({ top: 12, behavior: 'auto' })
    const target = pointerDropTargetAt(drag.id, event.clientX, event.clientY)
    pointerDropRef.current = target
    setDropTarget(target)
  }

  const finishPointerDrag = (event: ReactPointerEvent<HTMLSpanElement>) => {
    const drag = pointerDragRef.current
    if (!drag || event.pointerId !== drag.pointerId) return
    event.preventDefault()
    const target = pointerDropTargetAt(drag.id, event.clientX, event.clientY) ?? pointerDropRef.current
    if (event.currentTarget.hasPointerCapture(event.pointerId)) {
      event.currentTarget.releasePointerCapture(event.pointerId)
    }
    pointerDragRef.current = null
    pointerDropRef.current = null
    if (target) void dropServer(target.id, target.after, drag.id)
    else {
      setDraggingID(null)
      setDropTarget(null)
    }
  }

  const cancelPointerDrag = (event: ReactPointerEvent<HTMLSpanElement>) => {
    const drag = pointerDragRef.current
    if (!drag || event.pointerId !== drag.pointerId) return
    if (event.currentTarget.hasPointerCapture(event.pointerId)) {
      event.currentTarget.releasePointerCapture(event.pointerId)
    }
    pointerDragRef.current = null
    pointerDropRef.current = null
    setDraggingID(null)
    setDropTarget(null)
  }

  const online = servers.filter((s) => s.online)
  const totalDown = online.reduce((sum, s) => sum + (s.traffic_available ? s.traffic_download_rate ?? 0 : 0), 0)
  const totalUp = online.reduce((sum, s) => sum + (s.traffic_available ? s.traffic_upload_rate ?? 0 : 0), 0)
  const shown = servers.filter((s) => filter === 'all' || (filter === 'online') === s.online)
  const emptyDescription = servers.length === 0
    ? '暂无服务器'
    : filter === 'online'
      ? '暂无在线服务器'
      : filter === 'offline'
        ? '暂无离线服务器'
        : '暂无服务器'
  const open_ = (s: Server) => openServer(s)
  // Reordering a filtered view would move servers relative to hidden rows.
  const canSort = filter === 'all'

  return (
    <div className="srv-page">
      <PageHeader
        title="服务器"
      />
      <Stats items={[
        { label: '在线节点', value: <>{online.length}<span className="srv-stat-total"> / {servers.length}</span></> },
        {
          label: '实时速率',
          value: (
            <span className="srv-stat-rate">
              <span>↓ {rate(totalDown)}</span>
              <span className="srv-stat-rate-up">↑ {rate(totalUp)}</span>
            </span>
          ),
        },
        { label: '今日流量', value: todayTraffic !== null ? formatBytes(todayTraffic) : '—' },
        { label: '用户数量', value: usersTotal !== null ? <Link className="entity-link" to="/admin/users">{usersTotal}</Link> : '—' },
      ]} />
      <Pills
        label="筛选"
        active={filter}
        onChange={setFilter}
        items={[
          { key: 'all', label: '全部', count: servers.length },
          { key: 'online', label: '在线', count: online.length },
          { key: 'offline', label: '离线', count: servers.length - online.length },
        ]}
        actions={<>
          <Dropdown placement="bottomRight" menu={{ items: [
            { key: 'singbox', label: '更新 sing-box', disabled: updatingSingbox, onClick: handleUpdateSingbox },
            { key: 'agent', label: '同步 Agent', disabled: updatingAll, onClick: handleUpdateAllAgents },
          ] }}>
            <Button loading={updatingSingbox || updatingAll}>
              {updatingSingbox
                ? (singboxBatchProgress ? `更新中 ${singboxBatchProgress.completed}/${singboxBatchProgress.requested}` : '更新中')
                : updatingAll
                  ? (agentBatchProgress ? `同步中 ${agentBatchProgress.completed}/${agentBatchProgress.requested}` : '同步中')
                  : '批量维护'}{' '}
              <ChevronDown style={{ fontSize: 10 }} />
            </Button>
          </Dropdown>
          <Button type="primary" icon={<Plus />} onClick={openCreate}>新增服务器</Button>
        </>}
      />
      <RequestState loading={loading} error={loadError} hasData={servers.length > 0} empty={shown.length === 0} emptyDescription={emptyDescription} onRetry={() => load()}>
      <div className="srv-list" role="list">
        {shown.map((s) => {
          const memPct = s.mem_total ? Math.round((s.mem_used / s.mem_total) * 100) : null
          const dropClass = dropTarget?.id === s.id ? (dropTarget.after ? ' is-drop-after' : ' is-drop-before') : ''
          return (
            <div
              key={s.id}
              role="listitem"
              data-server-id={s.id}
              className={`srv-row${s.online ? '' : ' is-offline'}${draggingID === s.id ? ' is-dragging' : ''}${dropClass}`}
              onClick={(e) => {
                if (!e.currentTarget.contains(e.target as Node)) return
                if ((e.target as Element).closest('button, a, input, [role="button"], .ui-dropdown') || window.getSelection()?.toString()) return
                open_(s)
              }}
              onDragOver={(e) => {
                if (draggingID === null || draggingID === s.id) return
                e.preventDefault()
                e.dataTransfer.dropEffect = 'move'
                const rect = e.currentTarget.getBoundingClientRect()
                setDropTarget({ id: s.id, after: e.clientY >= rect.top + rect.height / 2 })
              }}
              onDrop={(e) => {
                if (draggingID === null) return
                e.preventDefault()
                e.stopPropagation()
                const rect = e.currentTarget.getBoundingClientRect()
                void dropServer(s.id, e.clientY >= rect.top + rect.height / 2)
              }}
            >
              <span
                className={`srv-drag${canSort ? '' : ' is-hidden'}`}
                draggable={!isMobile && !sorting && canSort}
                aria-hidden={!canSort || undefined}
                tabIndex={canSort ? 0 : -1}
                role="button"
                aria-label={`拖动 ${s.name} 排序`}
                aria-describedby="server-sort-help"
                onKeyDown={(e) => {
                  if (!canSort) return
                  if (e.key === 'ArrowUp' || e.key === 'ArrowDown') {
                    e.preventDefault()
                    moveServerByKeyboard(s, e.key === 'ArrowUp' ? -1 : 1)
                  }
                }}
                onPointerDown={(e) => { if (canSort) handlePointerDragStart(e, s) }}
                onPointerMove={handlePointerDragMove}
                onPointerUp={finishPointerDrag}
                onPointerCancel={cancelPointerDrag}
                onDragStart={(e) => startDrag(e, s)}
                onDragEnd={() => {
                  setDraggingID(null)
                  setDropTarget(null)
                  pointerDragRef.current = null
                  pointerDropRef.current = null
                }}
              >
                <ChevronsUpDown />
              </span>
              <div className="srv-name">
                <a href={`/admin/servers/${s.id}`} onClick={(e) => { e.preventDefault(); open_(s) }}>{s.name}</a>
                {s.remark?.trim() && <span className="srv-remark" title={s.remark}>{s.remark}</span>}
              </div>
              <div className="srv-status"><Status tone={s.online ? 'ok' : 'off'}>{s.online ? '在线' : '离线'}</Status></div>
              <div className="srv-version">
                <span>{s.singbox_installed ? `sing-box ${s.singbox_version || ''}` : '未安装 sing-box'}{s.singbox_has_update && <i className="srv-up" title={`可升级至 ${s.singbox_latest_version || ''}`}>↑</i>}</span>
                <small>Agent {s.agent_version || '—'}{s.online && s.agent_has_update && <i className="srv-up" title={`同步至 ${s.agent_latest_version || latestAgentVer}`}>↑</i>}</small>
              </div>
              <div className="srv-load">
                <span className="srv-label">负载 / 内存</span>
                <span>{s.online ? s.load1.toFixed(2) : '—'}<span className="faint"> · </span><span className={memPct !== null && s.online && memPct >= 85 ? 'srv-hot' : undefined}>{s.online && memPct !== null ? `${memPct}%` : '—'}</span></span>
              </div>
              <div className="srv-rate mono">
                <span>↓ {s.online && s.traffic_available ? rate(s.traffic_download_rate ?? 0) : '—'}</span>
                <span className="faint">↑ {s.online && s.traffic_available ? rate(s.traffic_upload_rate ?? 0) : '—'}</span>
              </div>
              <div className="ui-row-actions">
                {!s.online && (
                  <Button
                    size="small"
                    type="text"
                    icon={<Terminal />}
                    title="安装命令"
                    aria-label={`安装命令 ${s.name}`}
                    loading={installLoadingID === s.id}
                    onClick={() => void openInstallCommand(s)}
                  />
                )}
                <Button size="small" type="text" icon={<Pencil />} aria-label={`编辑 ${s.name}`} onClick={() => openEdit(s)} />
                <Button size="small" type="text" icon={<Trash2 />} aria-label={`删除 ${s.name}`} onClick={() => onDelete(s)} />
              </div>
            </div>
          )
        })}
      </div>
      </RequestState>
      <span id="server-sort-help" className="sr-only">使用方向键调整服务器顺序</span>
      <div className="sr-only" aria-live="polite" aria-atomic="true">{sortAnnouncement}</div>

      <Modal
        title={editing ? `编辑 ${editing.name}` : '新增服务器'}
        width={MODAL_SM}
        open={open}
        onOk={onSubmit}
        onCancel={() => setOpen(false)}
        confirmLoading={saving}
      >
        <Form form={form} layout="vertical" initialValues={{ traffic_reset_day: 1 }} onFinish={onSubmit}>
          <Form.Item name="name" label="名称" rules={[{ required: true }]}>
            <Input />
          </Form.Item>
          <Form.Item name="address" label="域名">
            <Input />
          </Form.Item>
          <Form.Item name="remark" label="备注">
            <Input />
          </Form.Item>
          <Form.Item name="traffic_reset_day" label="流量重置日" rules={[{ required: true }]}>
            <Select options={Array.from({ length: 31 }, (_, index) => ({ value: index + 1, label: `每月 ${index + 1} 日` }))} />
          </Form.Item>
        </Form>
      </Modal>

      <InstallSingboxModal
        title="批量更新 sing-box"
        okText="开始更新"
        open={singboxModalOpen}
        form={singboxForm}
        onCancel={() => setSingboxModalOpen(false)}
        onConfirm={doUpdateSingbox}
      />
    </div>
  )
}
