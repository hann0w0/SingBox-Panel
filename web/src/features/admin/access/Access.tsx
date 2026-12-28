import { memo, useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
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
import { message } from '../../../components/ui/toast'
import {
  ChevronDown,
  ChevronRight,
  ChevronsUpDown,
  Pencil,
  RotateCcw,
  Trash2,
  Undo2,
  X,
} from 'lucide-react'
import {
  errMsg,
  getUserAccess,
  listCustomNodes,
  listServers,
  updateUserAccess,
} from '../../../lib/api'
import type { AdminPrivateOutbound, CustomNode, UserForward, UserNodeOrderItem } from '../../../lib/api'
import type { Inbound, Server } from '../../../lib/types'
import { nodeTypeLabel, protocolOf } from './nodeLabels'
import { formatProtocolShortLabel } from '../../../lib/protocols'
import { formatHostPort, inboundConnectionHost, inboundConnectionPort } from '../../../lib/nodeAddress'
import { RequestState } from '../../../components/RequestState'
import { Pills } from '../../../components/PageShell'
import '../../../styles/users.css'

// ======================= 节点分配 =======================

type AccessKind = 'managed' | 'custom'

interface AccessNodeItem {
  id: number
  kind: AccessKind
  name: string
  serverId?: number
  serverName?: string
  detail: string
  protocol: string
  enabled: boolean
}

function formatManagedNodeDisplayName(serverName: string, typ: string, countOnServer: number): string {
  const trimmedServer = serverName.trim()
  if (countOnServer <= 1 && trimmedServer) return trimmedServer
  const proto = formatProtocolShortLabel(typ) || nodeTypeLabel[typ.trim().toLowerCase()] || typ.trim().toUpperCase()
  return trimmedServer ? `${trimmedServer}-${proto}` : proto
}

interface AccessGroup {
  key: string
  label: string
  meta: string
  items: AccessNodeItem[]
}

function userNodeOrderKey(item: UserNodeOrderItem) {
  return `${item.node_type}:${item.node_id}`
}

const AccessItem = memo(function AccessItem({ item, checked, disabled, onToggle }: {
  item: AccessNodeItem
  checked: boolean
  disabled: boolean
  onToggle: (item: AccessNodeItem, checked: boolean) => void
}) {
  const statusId = useId()
  return (
    <label
      className={`ui-checkbox-wrapper um-access-chip${checked ? ' ui-checkbox-wrapper-checked checked' : ''}${disabled ? ' disabled' : ''}`}
      title={item.detail}
    >
      <Checkbox
        className="ui-checkbox"
        aria-label={`分配 ${item.name}`}
        aria-describedby={item.enabled ? undefined : statusId}
        checked={checked}
        disabled={disabled}
        onCheckedChange={(value) => onToggle(item, value === true)}
      />
      <span>
        <span className="um-access-chip-name">{item.name}</span>
        <span className="um-access-chip-proto">{nodeTypeLabel[item.protocol] || item.protocol || '-'}</span>
        {!item.enabled ? <span id={statusId} className="um-access-node-off">停用</span> : null}
      </span>
    </label>
  )
})

export function UserAccessEditor({
  userId,
  onStateChange,
  assignOpen = false,
  onAssignClose,
  forwards = [],
  outbounds = [],
  onDeleteForward,
  onDeleteOutbound,
}: {
  userId: number
  onStateChange: (state: { dirty: boolean; saving: boolean }) => void
  assignOpen?: boolean
  onAssignClose?: () => void
  forwards?: UserForward[]
  outbounds?: AdminPrivateOutbound[]
  onDeleteForward?: (forward: UserForward) => void
  onDeleteOutbound?: (outbound: AdminPrivateOutbound) => void
}) {
  const [nodes, setNodes] = useState<CustomNode[]>([])
  const [servers, setServers] = useState<Server[]>([])
  const [loadedServerIDs, setLoadedServerIDs] = useState<number[]>([])
  const [loadedServerWide, setLoadedServerWide] = useState(false)
  const [loadedInboundIDs, setLoadedInboundIDs] = useState<number[]>([])
  const [loadedCustomNodeIDs, setLoadedCustomNodeIDs] = useState<number[]>([])
  const [loadedNodeOrder, setLoadedNodeOrder] = useState<UserNodeOrderItem[]>([])
  const [inboundIDs, setInboundIDs] = useState<number[]>([])
  const [customNodeIDs, setCustomNodeIDs] = useState<number[]>([])
  const [nodeOrder, setNodeOrder] = useState<UserNodeOrderItem[]>([])
  const [accessLoading, setAccessLoading] = useState(true)
  const [accessLoaded, setAccessLoaded] = useState(false)
  const [accessError, setAccessError] = useState<string | null>(null)
  const [retryKey, setRetryKey] = useState(0)
  const [saving, setSaving] = useState(false)
  const saveLockRef = useRef(false)
  const assignmentSessionRef = useRef(0)
  const [activeNodeTab, setActiveNodeTab] = useState<'managed' | 'custom'>('managed')
  const [expandedGroups, setExpandedGroups] = useState<Set<string>>(() => new Set())
  const [draggedNodeKey, setDraggedNodeKey] = useState<string | null>(null)
  const [dropIndex, setDropIndex] = useState<number | null>(null)
  const [sortAnnouncement, setSortAnnouncement] = useState('')
  const [mobileRename, setMobileRename] = useState<{ key: string; defaultName: string; value: string } | null>(null)

  const nodeOrderRef = useRef(nodeOrder)
  const customNameCacheRef = useRef(new Map<string, string>())
  const scrollContainerRef = useRef<HTMLDivElement>(null)
  const orderRowRefs = useRef(new Map<string, HTMLTableRowElement>())
  const pointerDragRef = useRef<{
    key: string
    pointerId: number
    sourceIndex: number
    startY: number
    clientY: number
    moved: boolean
    handle: HTMLElement
  } | null>(null)
  const dropIndexRef = useRef<number | null>(null)
  const dragFrameRef = useRef<number | null>(null)
  const footerRef = useRef<HTMLElement>(null)

  nodeOrderRef.current = nodeOrder

  useLayoutEffect(() => {
    assignmentSessionRef.current += 1
    saveLockRef.current = false
    setSaving(false)
    return () => {
      assignmentSessionRef.current += 1
      if (dragFrameRef.current !== null) cancelAnimationFrame(dragFrameRef.current)
      pointerDragRef.current = null
    }
  }, [userId])

  useEffect(() => {
    const controller = new AbortController()
    setAccessLoaded(false)
    setAccessLoading(true)
    setAccessError(null)
    Promise.all([getUserAccess(userId, controller.signal), listServers(controller.signal), listCustomNodes(controller.signal)])
      .then(([access, nextServers, nextNodes]) => {
        if (controller.signal.aborted) return
        setServers(nextServers)
        setNodes(nextNodes)
        const initialOrder = access.node_order ?? []
        customNameCacheRef.current.clear()
        for (const item of initialOrder) {
          if (item.custom_name) customNameCacheRef.current.set(userNodeOrderKey(item), item.custom_name)
        }
        setLoadedServerIDs(access.server_ids ?? [])
        setLoadedServerWide(!!access.server_wide)
        setLoadedInboundIDs(access.inbound_ids)
        setLoadedCustomNodeIDs(access.custom_node_ids)
        setLoadedNodeOrder(initialOrder)
        setInboundIDs(access.inbound_ids)
        setCustomNodeIDs(access.custom_node_ids)
        setNodeOrder(initialOrder)
        setAccessLoaded(true)
      })
      .catch((e) => {
        if (controller.signal.aborted) return
        setAccessError(errMsg(e))
      })
      .finally(() => {
        if (!controller.signal.aborted) setAccessLoading(false)
      })
    return () => controller.abort()
  }, [userId, retryKey])

  const managedGroups = useMemo<AccessGroup[]>(() =>
    servers.map((server) => ({
      key: `server:${server.id}`,
      label: server.name,
      meta: [server.region, server.address || server.public_ip].filter(Boolean).join(' · '),
      items: (server.inbounds ?? []).map((inbound: Inbound) => ({
        id: inbound.id,
        kind: 'managed' as const,
        name: inbound.tag || nodeTypeLabel[inbound.type] || inbound.type,
        serverId: server.id,
        serverName: server.name,
        detail: formatHostPort(inboundConnectionHost(server, inbound.settings), inboundConnectionPort(inbound), '-'),
        protocol: inbound.type,
        enabled: inbound.enabled !== false,
      })),
    })).filter((group) => group.items.length > 0), [servers])

  const customGroups = useMemo<AccessGroup[]>(() => {
    if (nodes.length === 0) return []
    const byGroup = new Map<string, AccessNodeItem[]>()
    for (const node of nodes) {
      const group = (node.group || '').trim()
      const key = group || '__none__'
      if (!byGroup.has(key)) byGroup.set(key, [])
      byGroup.get(key)!.push({
        id: node.id,
        kind: 'custom' as const,
        name: node.name || '未命名节点',
        detail: formatHostPort(node.address, node.port, '分享链接'),
        protocol: node.link?.trim() ? protocolOf(node.link) : node.protocol,
        enabled: true,
      })
    }
    const groups: AccessGroup[] = []
    for (const [key, items] of byGroup) {
      groups.push({
        key: `custom:${key}`,
        label: key === '__none__' ? '未分组' : key,
        meta: key === '__none__' ? '未设置分组' : '',
        items,
      })
    }
    return groups.sort((a, b) => {
      if (a.label === '未分组') return 1
      if (b.label === '未分组') return -1
      return a.label.localeCompare(b.label, 'zh')
    })
  }, [nodes])

  const allGroupKeys = useMemo(
    () => (activeNodeTab === 'managed' ? managedGroups : customGroups).map((g) => g.key),
    [activeNodeTab, customGroups, managedGroups],
  )

  const allNodeGroups = useMemo(
    () => [...managedGroups, ...customGroups],
    [customGroups, managedGroups],
  )

  const selectedInboundSet = useMemo(() => new Set(inboundIDs), [inboundIDs])
  const selectedCustomSet = useMemo(() => new Set(customNodeIDs), [customNodeIDs])
  const isSelected = (item: AccessNodeItem) => (
    item.kind === 'managed' ? selectedInboundSet.has(item.id) : selectedCustomSet.has(item.id)
  )

  const isDirty = useMemo(() => {
    const equal = (a: number[], b: number[]) => {
      if (a.length !== b.length) return false
      const selected = new Set(a)
      return b.every((id) => selected.has(id))
    }
    const sameOrder = loadedNodeOrder.length === nodeOrder.length
      && loadedNodeOrder.every((item, index) =>
        userNodeOrderKey(item) === userNodeOrderKey(nodeOrder[index])
        && (item.custom_name ?? '').trim() === (nodeOrder[index].custom_name ?? '').trim(),
      )
    return !equal(loadedInboundIDs, inboundIDs) || !equal(loadedCustomNodeIDs, customNodeIDs) || !sameOrder
  }, [customNodeIDs, inboundIDs, loadedCustomNodeIDs, loadedInboundIDs, loadedNodeOrder, nodeOrder])

  useEffect(() => {
    onStateChange({ dirty: isDirty, saving })
  }, [isDirty, saving, onStateChange])

  const sameIDs = useCallback((a: number[], b: number[]) => {
    if (a.length !== b.length) return false
    const selected = new Set(a)
    return b.every((id) => selected.has(id))
  }, [])

  const setIDs = useCallback((kind: AccessKind, ids: number[], checked: boolean) => {
    const update = (current: number[]) => {
      const next = new Set(current)
      for (const id of ids) {
        if (checked) next.add(id)
        else next.delete(id)
      }
      return [...next]
    }
    if (kind === 'managed') setInboundIDs(update)
    else setCustomNodeIDs(update)
    setNodeOrder((current) => {
      const changedKeys = new Set(ids.map((id) => `${kind}:${id}`))
      if (!checked) {
        for (const item of current) {
          const key = userNodeOrderKey(item)
          if (changedKeys.has(key) && item.custom_name) {
            customNameCacheRef.current.set(key, item.custom_name)
          }
        }
        return current.filter((item) => !changedKeys.has(userNodeOrderKey(item)))
      }
      const existing = new Set(current.map(userNodeOrderKey))
      const additions = ids
        .map((id) => {
          const key = `${kind}:${id}`
          const cachedName = customNameCacheRef.current.get(key)
          return (cachedName
            ? { node_type: kind, node_id: id, custom_name: cachedName }
            : { node_type: kind, node_id: id }) as UserNodeOrderItem
        })
        .filter((item) => !existing.has(userNodeOrderKey(item)))
      return [...current, ...additions]
    })
  }, [])

  const updateNodeCustomName = useCallback((key: string, customName: string) => {
    if (customName) customNameCacheRef.current.set(key, customName)
    else customNameCacheRef.current.delete(key)
    setNodeOrder((current) => current.map((item) => (
      userNodeOrderKey(item) === key
        ? { ...item, custom_name: customName || undefined }
        : item
    )))
  }, [])

  const toggleItem = useCallback((item: AccessNodeItem, checked: boolean) => {
    setIDs(item.kind, [item.id], checked)
  }, [setIDs])

  const toggleGroupExpanded = (key: string) => {
    setExpandedGroups((current) => {
      const next = new Set(current)
      if (next.has(key)) next.delete(key)
      else next.add(key)
      return next
    })
  }

  const allCollapsed = allGroupKeys.length > 0 && allGroupKeys.every((key) => !expandedGroups.has(key))
  const toggleAllGroups = () => {
    setExpandedGroups(allCollapsed ? new Set(allGroupKeys) : new Set())
  }

  const discardChanges = () => {
    setMobileRename(null)
    customNameCacheRef.current.clear()
    for (const item of loadedNodeOrder) {
      if (item.custom_name) customNameCacheRef.current.set(userNodeOrderKey(item), item.custom_name)
    }
    setInboundIDs(loadedInboundIDs)
    setCustomNodeIDs(loadedCustomNodeIDs)
    setNodeOrder(loadedNodeOrder)
  }

  const moveNodeOrder = useCallback((from: number, to: number) => {
    const current = nodeOrderRef.current
    if (from < 0 || to < 0 || from >= current.length || to >= current.length || from === to) return
    const next = [...current]
    const [moved] = next.splice(from, 1)
    next.splice(to, 0, moved)
    nodeOrderRef.current = next
    setNodeOrder(next)
    setSortAnnouncement(`${moved.node_type === 'managed' ? '面板节点' : '外部节点'} #${moved.node_id} 已移动到第 ${to + 1} 位`)
  }, [])

  const clearPointerDrag = useCallback(() => {
    const drag = pointerDragRef.current
    pointerDragRef.current = null
    dropIndexRef.current = null
    if (dragFrameRef.current !== null) cancelAnimationFrame(dragFrameRef.current)
    dragFrameRef.current = null
    if (drag?.handle.hasPointerCapture(drag.pointerId)) drag.handle.releasePointerCapture(drag.pointerId)
    setDraggedNodeKey(null)
    setDropIndex(null)
  }, [])

  const finishPointerDrag = useCallback((event: React.PointerEvent<HTMLElement>) => {
    const drag = pointerDragRef.current
    if (!drag || event.pointerId !== drag.pointerId) return
    const targetIndex = dropIndexRef.current
    clearPointerDrag()
    if (targetIndex !== null) moveNodeOrder(drag.sourceIndex, targetIndex)
  }, [clearPointerDrag, moveNodeOrder])

  const cancelPointerDrag = useCallback((event: React.PointerEvent<HTMLElement>) => {
    const drag = pointerDragRef.current
    if (!drag || event.pointerId !== drag.pointerId) return
    clearPointerDrag()
  }, [clearPointerDrag])

  const handlePointerDragStart = useCallback((event: React.PointerEvent<HTMLElement>, key: string, index: number) => {
    if (saving || pointerDragRef.current || event.button !== 0) return
    event.preventDefault()
    event.stopPropagation()
    event.currentTarget.focus({ preventScroll: true })
    event.currentTarget.setPointerCapture(event.pointerId)
    pointerDragRef.current = {
      key,
      pointerId: event.pointerId,
      sourceIndex: index,
      startY: event.clientY,
      clientY: event.clientY,
      moved: false,
      handle: event.currentTarget,
    }
    dropIndexRef.current = null
    setDropIndex(null)
  }, [saving])

  const updatePointerDrop = useCallback(() => {
    const drag = pointerDragRef.current
    if (!drag?.moved) return
    const list = scrollContainerRef.current
    if (list) {
      const listRect = list.getBoundingClientRect()
      const headerBottom = document.querySelector('.app-header')?.getBoundingClientRect().bottom ?? 0
      const scrollWithinList = list.scrollHeight > list.clientHeight
      const top = Math.max(0, headerBottom, scrollWithinList ? listRect.top : 0)
      const bottom = Math.min(
        window.innerHeight,
        scrollWithinList ? listRect.bottom : window.innerHeight,
        footerRef.current?.getBoundingClientRect().top ?? window.innerHeight,
      )
      const edgeSize = Math.max(0, Math.min(48, (bottom - top) / 4))
      const offset = drag.clientY < top + edgeSize ? -10 : drag.clientY > bottom - edgeSize ? 10 : 0
      if (scrollWithinList) list.scrollTop += offset
      else if (offset) window.scrollBy(0, offset)
    }
    const currentOrder = nodeOrderRef.current
    const remaining = currentOrder.filter((item) => userNodeOrderKey(item) !== drag.key)
    let targetIndex = remaining.length
    for (let index = 0; index < remaining.length; index += 1) {
      const item = remaining[index]
      const element = orderRowRefs.current.get(userNodeOrderKey(item))
      if (!element) continue
      const rect = element.getBoundingClientRect()
      if (drag.clientY <= rect.top + rect.height / 2) {
        targetIndex = index
        break
      }
    }
    dropIndexRef.current = targetIndex
    setDropIndex(targetIndex)
  }, [])

  const handlePointerDragMove = useCallback((event: React.PointerEvent<HTMLElement>) => {
    const drag = pointerDragRef.current
    if (!drag || event.pointerId !== drag.pointerId) return
    event.preventDefault()
    drag.clientY = event.clientY
    if (!drag.moved && Math.abs(drag.clientY - drag.startY) < 5) return
    drag.moved = true
    setDraggedNodeKey(drag.key)
    updatePointerDrop()
    if (dragFrameRef.current === null) {
      const scrollWhileHeld = () => {
        updatePointerDrop()
        dragFrameRef.current = requestAnimationFrame(scrollWhileHeld)
      }
      dragFrameRef.current = requestAnimationFrame(scrollWhileHeld)
    }
  }, [updatePointerDrop])

  const save = async () => {
    if (!accessLoaded || accessLoading || saveLockRef.current || !isDirty) return
    clearPointerDrag()
    saveLockRef.current = true
    const session = assignmentSessionRef.current
    setSaving(true)
    try {
      const preserveServerWide = loadedServerWide && sameIDs(loadedInboundIDs, inboundIDs)
      const access = await updateUserAccess(userId, {
        server_ids: preserveServerWide ? loadedServerIDs : [],
        inbound_ids: preserveServerWide ? [] : inboundIDs,
        custom_node_ids: customNodeIDs,
        node_order: nodeOrder,
      })
      if (session !== assignmentSessionRef.current) return
      setLoadedServerIDs(access.server_ids ?? [])
      setLoadedServerWide(!!access.server_wide)
      setLoadedInboundIDs(access.inbound_ids)
      setLoadedCustomNodeIDs(access.custom_node_ids)
      setLoadedNodeOrder(access.node_order)
      setInboundIDs(access.inbound_ids)
      setCustomNodeIDs(access.custom_node_ids)
      setNodeOrder(access.node_order)
      setMobileRename(null)
      message.success('已保存节点分配，更新客户端订阅后生效')
    } catch (e) {
      if (session === assignmentSessionRef.current) message.error(errMsg(e))
    } finally {
      if (session === assignmentSessionRef.current) {
        saveLockRef.current = false
        setSaving(false)
      }
    }
  }

  const renderGroupSections = (groupList: AccessGroup[]) => groupList.map((group) => {
    const groupSelectedCount = group.items.filter(isSelected).length
    const expanded = expandedGroups.has(group.key)
    const kinds = group.items.reduce<Record<AccessKind, number[]>>((result, item) => {
      result[item.kind].push(item.id)
      return result
    }, { managed: [], custom: [] })
    return (
      <section className="um-access-modal-group" key={group.key}>
        <div className="um-access-modal-group-head">
          <button
            type="button"
            className="um-access-group-toggle"
            onClick={() => toggleGroupExpanded(group.key)}
            title={expanded ? '收起' : '展开'}
            aria-label={`${expanded ? '收起' : '展开'} ${group.label}`}
            aria-expanded={expanded}
          >
            {expanded ? <ChevronDown /> : <ChevronRight />}
          </button>
          <Checkbox
            className="ui-checkbox"
            aria-label={`选择 ${group.label} 全部节点`}
            checked={groupSelectedCount === group.items.length && group.items.length > 0 ? true : groupSelectedCount > 0 ? 'indeterminate' : false}
            disabled={saving}
            onCheckedChange={(value) => {
              const next = value === true
              setIDs('managed', kinds.managed, next)
              setIDs('custom', kinds.custom, next)
            }}
          />
          <strong>{group.label === '未分组' ? <span className="um-access-group-unnamed">{group.label}</span> : group.label}</strong>
          {group.meta ? <small>{group.meta}</small> : null}
          <span className="um-access-group-count">{groupSelectedCount} / {group.items.length}</span>
        </div>
        {expanded ? (
          <div className="um-access-modal-items">
            {group.items.map((item) => (
              <AccessItem
                key={`${item.kind}:${item.id}`}
                item={item}
                checked={isSelected(item)}
                disabled={saving}
                onToggle={toggleItem}
              />
            ))}
          </div>
        ) : null}
      </section>
    )
  })

  const nodeItemMap = useMemo(() => {
    const result = new Map<string, AccessNodeItem>()
    for (const group of [...managedGroups, ...customGroups]) {
      for (const item of group.items) result.set(`${item.kind}:${item.id}`, item)
    }
    return result
  }, [customGroups, managedGroups])

  const serverInboundByKey = useMemo(() => {
    const map = new Map<string, { protocol: string; address: string }>()
    for (const server of servers) {
      for (const inb of server.inbounds ?? []) {
        map.set(`${server.id}:${inb.tag}`, {
          protocol: inb.type,
          address: formatHostPort(inboundConnectionHost(server, inb.settings), inboundConnectionPort(inb), '-'),
        })
      }
    }
    return map
  }, [servers])

  const selectedManagedPerServer = useMemo(() => {
    const counts = new Map<number, number>()
    for (const group of managedGroups) {
      for (const item of group.items) {
        if (item.enabled && selectedInboundSet.has(item.id) && item.serverId != null) {
          counts.set(item.serverId, (counts.get(item.serverId) ?? 0) + 1)
        }
      }
    }
    return counts
  }, [managedGroups, selectedInboundSet])

  const submitMobileRename = () => {
    if (!mobileRename) return
    const trimmed = mobileRename.value.trim()
    updateNodeCustomName(mobileRename.key, trimmed && trimmed !== mobileRename.defaultName ? trimmed : '')
    setMobileRename(null)
  }

  const hasAnyRows = nodeOrder.length > 0 || forwards.length > 0 || outbounds.length > 0

  const renderUnifiedTable = () => {
    if (!hasAnyRows) {
      return <div className="ui-empty">未分配节点</div>
    }
    const remainingOrder = draggedNodeKey
      ? nodeOrder.filter((candidate) => userNodeOrderKey(candidate) !== draggedNodeKey)
      : []
    const dropTargetKey = dropIndex === null
      ? null
      : remainingOrder[Math.min(dropIndex, Math.max(0, remainingOrder.length - 1))]
        ? userNodeOrderKey(remainingOrder[Math.min(dropIndex, Math.max(0, remainingOrder.length - 1))])
        : null
    const dropTargetAfter = dropIndex !== null && dropIndex >= remainingOrder.length

    return (
      <div className="ui-card um-node-card">
        <div className="um-node-scroll" ref={scrollContainerRef}>
          <table className="um-node-table">
            <colgroup>
              <col style={{ width: '38px' }} />
              <col style={{ width: '16%' }} />
              <col style={{ width: '44%' }} />
              <col style={{ width: '28%' }} />
              <col style={{ width: '64px' }} />
            </colgroup>
            <thead>
              <tr>
                <th aria-label="排序" />
                <th>协议</th>
                <th>节点名称</th>
                <th>服务器地址</th>
                <th className="is-center">操作</th>
              </tr>
            </thead>
            <tbody>
              {nodeOrder.map((orderItem, index) => {
                const key = userNodeOrderKey(orderItem)
                const item = nodeItemMap.get(key)
                const defaultName = item
                  ? (item.kind === 'managed' && item.serverName
                    ? formatManagedNodeDisplayName(
                      item.serverName,
                      item.protocol,
                      (item.serverId != null ? selectedManagedPerServer.get(item.serverId) : undefined) ?? 1,
                    )
                    : item.name)
                  : `节点 #${orderItem.node_id}`
                const displayName = (orderItem.custom_name ?? '').trim() || defaultName
                const hasCustomName = Boolean(orderItem.custom_name && orderItem.custom_name.trim() && orderItem.custom_name.trim() !== defaultName)
                const protocolLabel = item?.protocol ? (nodeTypeLabel[item.protocol] || item.protocol) : (orderItem.node_type === 'managed' ? '面板' : '外部')
                const address = item?.detail || '—'
                const dropClass = dropTargetKey === key
                  ? (dropTargetAfter ? ' sort-drop-after' : ' sort-drop-before')
                  : ''
                return (
                  <tr
                    key={key}
                    data-node-key={key}
                    className={`${draggedNodeKey === key ? 'dragging' : ''}${dropClass}`.trim() || undefined}
                    ref={(el) => {
                      if (el) orderRowRefs.current.set(key, el)
                      else orderRowRefs.current.delete(key)
                    }}
                  >
                    <td className="col-drag">
                      <button
                        type="button"
                        className="um-node-drag-handle"
                        disabled={saving}
                        onDragStart={(event) => event.preventDefault()}
                        aria-label={`调整第 ${index + 1} 个节点顺序`}
                        aria-describedby="access-sort-help"
                        onKeyDown={(event) => {
                          if (event.key === 'Escape') clearPointerDrag()
                          if (pointerDragRef.current) return
                          if (event.key === 'ArrowUp' || event.key === 'ArrowDown') {
                            event.preventDefault()
                            moveNodeOrder(index, index + (event.key === 'ArrowUp' ? -1 : 1))
                          }
                        }}
                        onPointerDown={(event) => handlePointerDragStart(event, key, index)}
                        onPointerMove={handlePointerDragMove}
                        onPointerUp={finishPointerDrag}
                        onPointerCancel={cancelPointerDrag}
                        onLostPointerCapture={cancelPointerDrag}
                      >
                        <ChevronsUpDown />
                      </button>
                    </td>
                    <td className="col-proto">
                      <div className="um-node-proto">
                        <span className="ui-tag">{protocolLabel}</span>
                        <span className="um-node-mobile-addr mono">{address}</span>
                      </div>
                    </td>
                    <td className="col-name">
                      <div className="um-node-desktop-name">
                        <div className="um-node-name-input-wrap">
                          <input
                            type="text"
                            className="um-node-name-input"
                            placeholder={defaultName}
                            aria-label={`自定义 ${defaultName} 的节点名称`}
                            aria-description="留空使用默认名称，仅对当前用户生效"
                            value={orderItem.custom_name ?? ''}
                            maxLength={128}
                            disabled={saving}
                            onMouseDown={(event) => event.stopPropagation()}
                            onPointerDown={(event) => event.stopPropagation()}
                            onChange={(event) => updateNodeCustomName(key, event.target.value)}
                            onBlur={(event) => {
                              const trimmed = event.target.value.trim()
                              if (trimmed === defaultName || trimmed !== event.target.value) {
                                updateNodeCustomName(key, trimmed === defaultName ? '' : trimmed)
                              }
                            }}
                            onKeyDown={(event) => {
                              if (event.nativeEvent.isComposing || event.keyCode === 229) return
                              if (event.key === 'Enter') event.currentTarget.blur()
                              if (event.key === 'Escape') {
                                updateNodeCustomName(key, '')
                                event.currentTarget.blur()
                              }
                            }}
                          />
                          {hasCustomName && !saving && (
                            <button
                              type="button"
                              className="um-node-name-reset"
                              title="恢复默认名称"
                              aria-label={`恢复 ${defaultName} 默认名称`}
                              onClick={() => updateNodeCustomName(key, '')}
                            >
                              <RotateCcw />
                            </button>
                          )}
                        </div>
                        {item?.enabled === false ? <span className="um-access-node-off">停用</span> : null}
                      </div>
                      <div className="um-node-mobile-name">
                        <span className="um-node-name-text" title={displayName}>{displayName}</span>
                        {item?.enabled === false ? <span className="um-access-node-off">停用</span> : null}
                      </div>
                    </td>
                    <td className="col-addr">
                      <span className="um-node-addr mono" title={address}>{address}</span>
                    </td>
                    <td className="col-ops is-center">
                      <Button
                        size="icon-sm"
                        variant="ghost"
                        className="um-node-mobile-rename size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                        title="重命名"
                        aria-label={`重命名 ${defaultName}`}
                        disabled={saving}
                        onClick={() => setMobileRename({ key, defaultName, value: orderItem.custom_name ?? '' })}
                      >
                        <Pencil className="size-3.5" />
                      </Button>
                      <Button
                        size="icon-sm"
                        variant="ghost"
                        className="um-node-delete-btn size-7 text-[var(--console-muted)] hover:text-[var(--console-error)]"
                        title="取消分配"
                        aria-label={`移除 ${defaultName}`}
                        disabled={saving}
                        onClick={() => setIDs(orderItem.node_type, [orderItem.node_id], false)}
                      >
                        <Trash2 className="size-3.5" />
                      </Button>
                    </td>
                  </tr>
                )
              })}

              {forwards.map((f) => {
                const matched = serverInboundByKey.get(`${f.server_id}:${f.inbound_tag}`)
                const proto = matched?.protocol ? (nodeTypeLabel[matched.protocol] || matched.protocol) : '转发'
                const addr = matched?.address || `${f.server_name} / ${f.inbound_tag}`
                const label = f.node_name || `${f.server_name} → ${f.outbound_tag}`
                return (
                  <tr key={`fwd:${f.id}`}>
                    <td className="col-drag">
                      <span className="um-node-drag-placeholder" aria-hidden="true">—</span>
                    </td>
                    <td className="col-proto">
                      <div className="um-node-proto">
                        <span className="ui-tag">{proto}</span>
                        <span className="um-node-proto-sub is-chain">{f.outbound_tag}</span>
                        <span className="um-node-mobile-addr mono">{addr}</span>
                      </div>
                    </td>
                    <td className="col-name">
                      <span className="um-node-name-static">
                        <Link className="entity-link um-node-name-text" to={`/admin/servers/${f.server_id}/inbounds`} title={label}>
                          {label}
                        </Link>
                        {!f.enabled && <span className="um-access-node-off">未生效</span>}
                      </span>
                    </td>
                    <td className="col-addr">
                      <span className="um-node-addr mono" title={addr}>{addr}</span>
                    </td>
                    <td className="col-ops is-center">
                      {onDeleteForward && (
                        <Button
                          size="icon-sm"
                          variant="ghost"
                          className="um-node-delete-btn size-7 text-[var(--console-muted)] hover:text-[var(--console-error)]"
                          title="删除转发"
                          aria-label={`删除转发 ${f.node_name || f.id}`}
                          onClick={() => onDeleteForward(f)}
                        >
                          <Trash2 className="size-3.5" />
                        </Button>
                      )}
                    </td>
                  </tr>
                )
              })}

              {outbounds.map((ob) => (
                <tr key={`outbound:${ob.id}`}>
                  <td className="col-drag">
                    <span className="um-node-drag-placeholder" aria-hidden="true">—</span>
                  </td>
                  <td className="col-proto">
                    <div className="um-node-proto">
                      <span className="ui-tag">落地</span>
                    </div>
                  </td>
                  <td className="col-name">
                    <span className="um-node-name-static">
                      <span className="um-node-name-text is-muted mono">私有落地 #{ob.id}</span>
                    </span>
                  </td>
                  <td className="col-addr">
                    <span className="um-node-addr mono">—</span>
                  </td>
                  <td className="col-ops is-center">
                    {onDeleteOutbound && (
                      <Button
                        size="icon-sm"
                        variant="ghost"
                        className="um-node-delete-btn size-7 text-[var(--console-muted)] hover:text-[var(--console-error)]"
                        title="删除落地节点"
                        aria-label={`删除私有出站 #${ob.id}`}
                        onClick={() => onDeleteOutbound(ob)}
                      >
                        <Trash2 className="size-3.5" />
                      </Button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>
    )
  }

  const managedCount = managedGroups.reduce((sum, group) => sum + group.items.length, 0)
  const customCount = customGroups.reduce((sum, group) => sum + group.items.length, 0)
  const activeGroups = activeNodeTab === 'managed' ? managedGroups : customGroups

  return (
    <div className="um-access-editor">
      <RequestState loading={accessLoading} error={accessError} hasData={accessLoaded} onRetry={() => setRetryKey((value) => value + 1)}>
        {renderUnifiedTable()}
        {isDirty && (
          <footer ref={footerRef} className="um-access-footer um-access-page-footer">
            <span className="is-dirty" role="status">有未保存更改</span>
            <div className="um-access-footer-actions">
              <Button size="sm" variant="outline" className="h-[30px] gap-1.5 text-xs" disabled={saving} onClick={discardChanges}>
                <Undo2 className="size-3.5" />
                撤销
              </Button>
              <Button size="sm" className="h-[30px] text-xs" loading={saving} disabled={accessLoading || !accessLoaded} onClick={() => void save()}>
                保存更改
              </Button>
            </div>
          </footer>
        )}
      </RequestState>

      <Dialog open={assignOpen} onOpenChange={(open) => { if (!open) onAssignClose?.() }}>
        <DialogContent className="gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[760px]">
          <DialogHeader>
            <DialogTitle className="text-[15px] font-semibold">分配节点</DialogTitle>
          </DialogHeader>
          <div className="um-assign-modal-content">
            <Pills
              label="节点来源"
              active={activeNodeTab}
              onChange={(key) => setActiveNodeTab(key as 'managed' | 'custom')}
              items={[
                { key: 'managed', label: '面板节点', count: managedCount },
                { key: 'custom', label: '外部节点', count: customCount },
              ]}
              actions={allGroupKeys.length > 1 ? (
                <Button size="sm" variant="ghost" className="h-7 gap-1 px-2 text-xs" onClick={toggleAllGroups}>
                  {allCollapsed ? <ChevronDown className="size-3.5" /> : <ChevronRight className="size-3.5" />}
                  {allCollapsed ? '全部展开' : '全部收起'}
                </Button>
              ) : null}
            />
            {activeGroups.length === 0 ? (
              <div className="ui-empty">{allNodeGroups.length === 0 ? '暂无可分配节点' : activeNodeTab === 'managed' ? '暂无面板节点' : '暂无外部节点'}</div>
            ) : (
              <div className="um-access-modal-body um-assign-modal-scroll">{renderGroupSections(activeGroups)}</div>
            )}
          </div>
          <DialogFooter>
            <div className="um-assign-modal-foot w-full">
              <span className="muted">已选 {nodeOrder.length} 个节点</span>
              <Button className="h-[34px] px-4 text-[13px]" onClick={() => onAssignClose?.()}>完成</Button>
            </div>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <Dialog open={Boolean(mobileRename)} onOpenChange={(open) => { if (!open) setMobileRename(null) }}>
        <DialogContent className="gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[440px]">
          <DialogHeader>
            <DialogTitle className="text-[15px] font-semibold">重命名节点</DialogTitle>
          </DialogHeader>
          {mobileRename && (
            <div className="um-rename-modal-body">
              <span className="ui-input-affix-wrapper">
                <Input
                  autoFocus
                  className="ui-input h-auto border-0 bg-transparent shadow-none focus-visible:ring-0"
                  placeholder={mobileRename.defaultName}
                  aria-label={`自定义 ${mobileRename.defaultName} 的节点名称`}
                  value={mobileRename.value}
                  maxLength={128}
                  onChange={(event) => setMobileRename({ ...mobileRename, value: event.target.value })}
                  onKeyDown={(event) => {
                    if (event.nativeEvent.isComposing || event.keyCode === 229) return
                    if (event.key === 'Enter') {
                      event.preventDefault()
                      submitMobileRename()
                    }
                  }}
                />
                {mobileRename.value ? (
                  <button
                    type="button"
                    aria-label="清空"
                    className="ui-input-clear"
                    onClick={() => setMobileRename({ ...mobileRename, value: '' })}
                  >
                    <X size={14} />
                  </button>
                ) : null}
              </span>
              <div className="um-rename-modal-hint">默认名称：{mobileRename.defaultName}</div>
            </div>
          )}
          <DialogFooter>
            <Button variant="outline" className="h-[34px] px-3 text-[13px]" onClick={() => setMobileRename(null)}>取消</Button>
            <Button className="h-[34px] px-4 text-[13px]" onClick={submitMobileRename}>确定</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <span id="access-sort-help" className="sr-only">使用上方向键或下方向键调整节点顺序</span>
      <div className="sr-only" aria-live="polite" aria-atomic="true">{sortAnnouncement}</div>
    </div>
  )
}
