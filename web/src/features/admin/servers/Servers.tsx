import { useCallback, useEffect, useRef, useState, type DragEvent, type PointerEvent as ReactPointerEvent } from 'react'
import { Check, ChevronDown, ChevronsUpDown, Copy, Pencil, Plus, Terminal, Trash2 } from 'lucide-react'
import { Link, useNavigate, useSearchParams } from 'react-router-dom'
import { PageHeader, Pills, Stats, Status } from '../../../components/PageShell'
import { RequestState } from '../../../components/RequestState'
import { Alert } from '../../../components/ui/alert'
import {
  AlertDialog,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '../../../components/ui/alert-dialog'
import { Button } from '../../../components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '../../../components/ui/dialog'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '../../../components/ui/dropdown-menu'
import { Input } from '../../../components/ui/input'
import { Label } from '../../../components/ui/label'
import { message } from '../../../components/ui/toast'
import { createServer, deleteServer, errMsg, getOverview, getServer, getServersMeta, isCanceledRequest, startAgentUpdateJob, startSingboxInstallJob, updateServer, updateServerOrder, waitForAgentUpdateJob, waitForSingboxInstallJob } from '../../../lib/api'
import type { Server } from '../../../lib/types'
import { copyToClipboard, formatBytes } from '../../../lib/util'
import { useSSE, type SSEMessage } from '../../../hooks/useSSE'
import { useForegroundInterval } from '../../../hooks/useForegroundInterval'
import { applyServerLiveStatuses, parseServerLiveStatuses } from './liveServerStatus'
import '../../../styles/servers.css'
import { InstallSingboxModal } from './ServerDialogs'

const rate = (n: number) => `${formatBytes(n)}/s`

function useIsMobile() {
  const [isMobile, setIsMobile] = useState(() => (typeof window !== 'undefined' ? window.innerWidth < 768 : false))
  useEffect(() => {
    const update = () => setIsMobile(window.innerWidth < 768)
    window.addEventListener('resize', update)
    return () => window.removeEventListener('resize', update)
  }, [])
  return isMobile
}

type BatchFailureModalState = {
  title: string
  items: { server_id: number; server_name?: string; error?: string }[]
  fallbackError: string
  onRetry: () => void
}

export default function Servers() {
  const nav = useNavigate()
  const [searchParams, setSearchParams] = useSearchParams()
  const isMobile = useIsMobile()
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
  const [formName, setFormName] = useState('')
  const [formRemark, setFormRemark] = useState('')
  const [nameError, setNameError] = useState('')
  const [installCmd, setInstallCmd] = useState<string | null>(null)
  const [installCmdCopied, setInstallCmdCopied] = useState(false)
  const [confirmAgentBatchOpen, setConfirmAgentBatchOpen] = useState(false)
  const [batchFailureModal, setBatchFailureModal] = useState<BatchFailureModalState | null>(null)
  const [deletingServer, setDeletingServer] = useState<Server | null>(null)
  const [deletingBusy, setDeletingBusy] = useState(false)
  const [deleteError, setDeleteError] = useState<string | null>(null)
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
  const submitLock = useRef(false)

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
        setBatchFailureModal({
          title: `Agent 同步完成：${finished.succeeded} 台成功，${failures.length} 台失败`,
          items: failures,
          fallbackError: '同步失败',
          onRetry: () => { void runAgentBatch(failedIDs) },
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
    setConfirmAgentBatchOpen(true)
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
        setBatchFailureModal({
          title: `sing-box 更新完成：${finished.succeeded} 台成功，${failures.length} 台失败`,
          items: failures,
          fallbackError: 'sing-box 更新失败',
          onRetry: () => { void runSingboxBatch(failedIDs, options) },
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

  const doUpdateSingbox = async (values: { channel: string; version: string }) => {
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
    setFormName('')
    setFormRemark('')
    setNameError('')
    setOpen(true)
  }

  const openEdit = (s: Server) => {
    setEditing(s)
    setFormName(s.name)
    setFormRemark(s.remark || '')
    setNameError('')
    setOpen(true)
  }

  const showInstallCommandModal = (installCommand: string) => {
    setInstallCmdCopied(false)
    setInstallCmd(installCommand)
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
    const trimmedName = formName.trim()
    if (!trimmedName) {
      setNameError('请输入名称')
      return
    }
    setNameError('')
    submitLock.current = true
    setSaving(true)
    try {
      const payload = { name: trimmedName, remark: formRemark }
      if (editing) {
        await updateServer(editing.id, payload)
        message.success('已保存')
        setOpen(false)
        load()
        return
      }
      const { install_command } = await createServer(payload)
      setOpen(false)
      setFormName('')
      setFormRemark('')
      load()
      showInstallCommandModal(install_command)
    } catch (e) {
      message.error(errMsg(e))
    } finally {
      submitLock.current = false
      setSaving(false)
    }
  }

  const onDelete = (s: Server) => {
    setDeleteError(null)
    setDeletingServer(s)
  }

  const confirmDelete = async () => {
    if (!deletingServer || deletingBusy) return
    setDeletingBusy(true)
    setDeleteError(null)
    try {
      await deleteServer(deletingServer.id)
      message.success('面板节点已删除')
      setDeletingServer(null)
      load()
    } catch (e) {
      setDeleteError(errMsg(e))
    } finally {
      setDeletingBusy(false)
    }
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

    const orderedIDs = next.map((s) => s.id)
    setSorting(true)
    try {
      await updateServerOrder(orderedIDs)
      const orderRank = new Map(orderedIDs.map((id, idx) => [id, idx]))
      setServers((prev) => {
        const copy = [...prev]
        copy.sort((a, b) => (orderRank.get(a.id) ?? Number.MAX_SAFE_INTEGER) - (orderRank.get(b.id) ?? Number.MAX_SAFE_INTEGER))
        return copy
      })
      const newPosition = orderedIDs.indexOf(moved.id) + 1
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
      <PageHeader title="服务器" />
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
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="outline" className="h-[34px] gap-1.5 px-3 text-[13px]" loading={updatingSingbox || updatingAll}>
                {updatingSingbox
                  ? (singboxBatchProgress ? `更新中 ${singboxBatchProgress.completed}/${singboxBatchProgress.requested}` : '更新中')
                  : updatingAll
                    ? (agentBatchProgress ? `同步中 ${agentBatchProgress.completed}/${agentBatchProgress.requested}` : '同步中')
                    : '批量维护'}
                <ChevronDown className="size-3.5" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuItem disabled={updatingSingbox} onSelect={handleUpdateSingbox}>
                更新 sing-box
              </DropdownMenuItem>
              <DropdownMenuItem disabled={updatingAll} onSelect={handleUpdateAllAgents}>
                同步 Agent
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
          <Button className="h-[34px] gap-1.5 px-3 text-[13px]" onClick={openCreate}>
            <Plus className="size-3.5" />
            新增服务器
          </Button>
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
                    variant="ghost"
                    size="icon-sm"
                    className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                    title="安装命令"
                    aria-label={`安装命令 ${s.name}`}
                    loading={installLoadingID === s.id}
                    onClick={() => void openInstallCommand(s)}
                  >
                    {installLoadingID !== s.id && <Terminal className="size-3.5" />}
                  </Button>
                )}
                <Button
                  variant="ghost"
                  size="icon-sm"
                  className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                  aria-label={`编辑 ${s.name}`}
                  onClick={() => openEdit(s)}
                >
                  <Pencil className="size-3.5" />
                </Button>
                <Button
                  variant="ghost"
                  size="icon-sm"
                  className="size-7 text-[var(--console-muted)] hover:text-[var(--console-error)]"
                  aria-label={`删除 ${s.name}`}
                  onClick={() => onDelete(s)}
                >
                  <Trash2 className="size-3.5" />
                </Button>
              </div>
            </div>
          )
        })}
      </div>
      </RequestState>
      <span id="server-sort-help" className="sr-only">使用方向键调整服务器顺序</span>
      <div className="sr-only" aria-live="polite" aria-atomic="true">{sortAnnouncement}</div>

      <Dialog open={open} onOpenChange={(next) => { if (!next && !saving) setOpen(false) }}>
        <DialogContent className="gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[480px]">
          <DialogHeader>
            <DialogTitle className="text-[15px] font-semibold">
              {editing ? `编辑 ${editing.name}` : '新增服务器'}
            </DialogTitle>
          </DialogHeader>
          <form
            className="space-y-4"
            onSubmit={(e) => {
              e.preventDefault()
              void onSubmit()
            }}
          >
            <div className="space-y-1.5">
              <Label htmlFor="srv-form-name">名称</Label>
              <Input
                id="srv-form-name"
                value={formName}
                onChange={(e) => {
                  setFormName(e.target.value)
                  if (nameError) setNameError('')
                }}
              />
              {nameError && <p className="text-xs text-[var(--console-error)]">{nameError}</p>}
            </div>
            <div className="space-y-1.5">
              <Label htmlFor="srv-form-remark">备注</Label>
              <Input
                id="srv-form-remark"
                value={formRemark}
                onChange={(e) => setFormRemark(e.target.value)}
              />
            </div>
            <DialogFooter>
              <Button type="button" variant="outline" disabled={saving} onClick={() => setOpen(false)}>取消</Button>
              <Button type="submit" loading={saving}>确定</Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <Dialog open={!!installCmd} onOpenChange={(next) => { if (!next) setInstallCmd(null) }}>
        <DialogContent className="gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[640px]">
          <DialogHeader>
            <DialogTitle className="text-[15px] font-semibold">在服务器上以 root 执行</DialogTitle>
          </DialogHeader>
          {installCmd && (
            <div className="flex items-start gap-2 rounded-md border border-[var(--console-border)] bg-[var(--console-surface)] p-3">
              <code className="mono min-w-0 flex-1 whitespace-pre-wrap break-all text-xs leading-relaxed text-[var(--console-ink)]">
                {installCmd}
              </code>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                className="size-7 shrink-0"
                aria-label="复制安装命令"
                onClick={() => {
                  void copyToClipboard(installCmd)
                    .then(() => {
                      setInstallCmdCopied(true)
                      message.success('已复制')
                    })
                    .catch(() => message.error('复制失败'))
                }}
              >
                {installCmdCopied ? <Check className="size-3.5 text-[var(--console-success)]" /> : <Copy className="size-3.5" />}
              </Button>
            </div>
          )}
          <DialogFooter>
            <Button onClick={() => setInstallCmd(null)}>确定</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <AlertDialog open={!!deletingServer} onOpenChange={(next) => { if (!next && !deletingBusy) { setDeletingServer(null); setDeleteError(null) } }}>
        <AlertDialogContent className="rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] sm:max-w-[440px]">
          <AlertDialogHeader>
            <AlertDialogTitle className="text-[15px] font-semibold">删除服务器</AlertDialogTitle>
            <AlertDialogDescription className="text-[13px] text-[var(--console-muted)]">
              {deletingServer ? `确认从面板移除「${deletingServer.name}」？服务器上的程序和配置不受影响。` : ''}
            </AlertDialogDescription>
          </AlertDialogHeader>
          {deleteError && <Alert variant="destructive">{deleteError}</Alert>}
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deletingBusy}>取消</AlertDialogCancel>
            <Button variant="destructive" loading={deletingBusy} onClick={() => void confirmDelete()}>
              删除
            </Button>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      <AlertDialog open={confirmAgentBatchOpen} onOpenChange={setConfirmAgentBatchOpen}>
        <AlertDialogContent className="rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] sm:max-w-[440px]">
          <AlertDialogHeader>
            <AlertDialogTitle className="text-[15px] font-semibold">批量同步 Agent</AlertDialogTitle>
            <AlertDialogDescription className="text-[13px] text-[var(--console-muted)]">
              所有在线服务器将同步到当前 Agent 版本。
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel>取消</AlertDialogCancel>
            <Button
              onClick={() => {
                setConfirmAgentBatchOpen(false)
                void runAgentBatch()
              }}
            >
              确认同步
            </Button>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      <AlertDialog open={!!batchFailureModal} onOpenChange={(next) => { if (!next) setBatchFailureModal(null) }}>
        <AlertDialogContent className="rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] sm:max-w-[640px]">
          <AlertDialogHeader>
            <AlertDialogTitle className="text-[15px] font-semibold">{batchFailureModal?.title}</AlertDialogTitle>
          </AlertDialogHeader>
          {batchFailureModal && (
            <div className="max-h-80 space-y-2 overflow-y-auto text-sm">
              {batchFailureModal.items.map((item) => (
                <div key={item.server_id}>
                  <div className="font-medium">{item.server_name || `#${item.server_id}`}</div>
                  <div className="text-[13px] text-[var(--console-error)]">{item.error || batchFailureModal.fallbackError}</div>
                </div>
              ))}
            </div>
          )}
          <AlertDialogFooter>
            <AlertDialogCancel>关闭</AlertDialogCancel>
            {batchFailureModal && (
              <Button
                onClick={() => {
                  const retry = batchFailureModal.onRetry
                  setBatchFailureModal(null)
                  retry()
                }}
              >
                {`重试失败节点 (${batchFailureModal.items.length})`}
              </Button>
            )}
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>

      <InstallSingboxModal
        title="批量更新 sing-box"
        okText="开始更新"
        open={singboxModalOpen}
        onCancel={() => setSingboxModalOpen(false)}
        onConfirm={(values) => void doUpdateSingbox(values)}
      />
    </div>
  )
}
