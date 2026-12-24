import { useEffect, useMemo, useRef, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { Alert, Button, Modal, Table, message } from '../../../components/kit'
import type { ColumnsType } from '../../../components/kit'
import { Pencil, Trash2 } from 'lucide-react'
import { deleteUser, errMsg, isCanceledRequest, listCustomNodes, listServers, listUsers } from '../../../lib/api'
import type { CustomNode } from '../../../lib/api'
import { useAuth } from '../../../lib/store'
import type { Server, User } from '../../../lib/types'
import { formatBytes, relativeTime } from '../../../lib/util'
import { formatDateTime } from '../../../lib/time'
import { RequestState } from '../../../components/RequestState'
import { UserAccountDialog } from './UserDialogs'
import '../../../styles/users.css'

export default function Users() {
  const navigate = useNavigate()
  const currentUser = useAuth((state) => state.user)
  const [users, setUsers] = useState<User[]>([])
  const [editingUser, setEditingUser] = useState<User | null>(null)
  const [nodes, setNodes] = useState<CustomNode[]>([])
  const [servers, setServers] = useState<Server[]>([])
  const [loading, setLoading] = useState(false)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [nodesError, setNodesError] = useState<string | null>(null)
  const [serversError, setServersError] = useState<string | null>(null)
  const userLoadRef = useRef<{ generation: number; controller: AbortController | null }>({ generation: 0, controller: null })
  const nodeLoadRef = useRef<{ generation: number; controller: AbortController | null }>({ generation: 0, controller: null })
  const serverLoadRef = useRef<{ generation: number; controller: AbortController | null }>({ generation: 0, controller: null })
  const serverRefsByUser = useMemo(() => {
    const names = new Map(servers.map((server) => [server.id, server.name]))
    return new Map(users.map((user) => [user.id, (user.server_ids ?? []).map((id) => ({ id, name: names.get(id) ?? `#${id}` }))]))
  }, [users, servers])
  const externalGroupsByUser = useMemo(() => {
    const shared = new Map<string, number>()
    const adjustments = new Map<number, Map<string, number>>()
    for (const node of nodes) {
      const group = node.group || '未分组'
      if (node.all_users) shared.set(group, (shared.get(group) ?? 0) + 1)
      for (const userID of new Set(node.all_users ? node.excluded_user_ids : node.user_ids)) {
        const counts = adjustments.get(userID) ?? new Map<string, number>()
        counts.set(group, (counts.get(group) ?? 0) + (node.all_users ? -1 : 1))
        adjustments.set(userID, counts)
      }
    }
    return new Map(users.map((user) => {
      const counts = new Map(shared)
      for (const [group, count] of adjustments.get(user.id) ?? []) counts.set(group, (counts.get(group) ?? 0) + count)
      return [user.id, [...counts.entries()].filter(([, count]) => count > 0).sort((a, b) => b[1] - a[1])]
    }))
  }, [users, nodes])

  const load = () => {
    userLoadRef.current.controller?.abort()
    const controller = new AbortController()
    const generation = ++userLoadRef.current.generation
    userLoadRef.current.controller = controller
    setLoading(true)
    setLoadError(null)
    listUsers(controller.signal)
      .then((next) => {
        if (generation === userLoadRef.current.generation) setUsers(next)
      })
      .catch((e) => {
        if (generation === userLoadRef.current.generation && !controller.signal.aborted && !isCanceledRequest(e)) setLoadError(errMsg(e))
      })
      .finally(() => {
        if (generation === userLoadRef.current.generation) {
          userLoadRef.current.controller = null
          setLoading(false)
        }
      })
  }
  useEffect(() => {
    load()
    return () => {
      userLoadRef.current.generation++
      userLoadRef.current.controller?.abort()
    }
  }, [])

  const loadNodes = () => {
    nodeLoadRef.current.controller?.abort()
    const controller = new AbortController()
    const generation = ++nodeLoadRef.current.generation
    nodeLoadRef.current.controller = controller
    setNodesError(null)
    listCustomNodes(controller.signal)
      .then((next) => {
        if (generation === nodeLoadRef.current.generation) setNodes(next)
      })
      .catch((e) => {
        if (generation === nodeLoadRef.current.generation && !controller.signal.aborted && !isCanceledRequest(e)) setNodesError(errMsg(e))
      })
      .finally(() => {
        if (generation === nodeLoadRef.current.generation) {
          nodeLoadRef.current.controller = null
        }
      })
  }
  const loadServers = () => {
    serverLoadRef.current.controller?.abort()
    const controller = new AbortController()
    const generation = ++serverLoadRef.current.generation
    serverLoadRef.current.controller = controller
    setServersError(null)
    listServers(controller.signal)
      .then((next) => {
        if (generation === serverLoadRef.current.generation) setServers(next)
      })
      .catch((e) => {
        if (generation === serverLoadRef.current.generation && !controller.signal.aborted && !isCanceledRequest(e)) setServersError(errMsg(e))
      })
      .finally(() => {
        if (generation === serverLoadRef.current.generation) {
          serverLoadRef.current.controller = null
        }
      })
  }
  useEffect(() => {
    loadNodes()
    return () => {
      nodeLoadRef.current.generation++
      nodeLoadRef.current.controller?.abort()
    }
  }, [])
  useEffect(() => {
    loadServers()
    return () => {
      serverLoadRef.current.generation++
      serverLoadRef.current.controller?.abort()
    }
  }, [])

  const removeUser = (u: User) => Modal.confirm({
    title: '删除用户',
    content: `确认删除「${u.email}」？订阅和节点访问权限将失效，删除后无法恢复。`,
    okText: '删除',
    okType: 'danger',
    onOk: async () => {
      await deleteUser(u.id)
      message.success('已删除用户')
      load()
    },
  })

  const savedUser = (updated: User) => {
    setUsers((prev) => prev.map((item) => (item.id === updated.id ? { ...item, ...updated, traffic_quota: updated.traffic_quota ?? null } : item)))
    if (currentUser?.id === updated.id) useAuth.getState().setUser(updated)
  }

  const lastActive = (u: User) => {
    const login = u.last_login_at ? new Date(u.last_login_at).getTime() : 0
    const sub = u.last_sub_at ? new Date(u.last_sub_at).getTime() : 0
    if (!login && !sub) return null
    return sub >= login
      ? { at: u.last_sub_at!, what: `更新订阅${u.last_sub_client ? ` · ${u.last_sub_client}` : ''}`, ip: u.last_sub_ip }
      : { at: u.last_login_at!, what: '登录面板', ip: u.last_login_ip }
  }

  const columns: ColumnsType<User> = [
    {
      title: '用户',
      key: 'email',
      render: (_, u) => (
        <span className="um-user">
          <Link className="um-user-name um-user-link" to={`/admin/users/${u.id}`} aria-label={`管理 ${u.email}`} onClick={(event) => event.stopPropagation()}>{u.email}</Link>
          {u.role === 'admin' ? <span className="ui-tag">管理员</span> : null}
        </span>
      ),
    },
    {
      title: '节点',
      key: 'nodes',
      responsive: ['sm'],
      render: (_, u) => {
        // Panel nodes by server, external nodes by group; no per-node detail.
        const chips = [
          ...(serverRefsByUser.get(u.id) ?? []).map((srv) => ({ key: `s-${srv.id}`, label: srv.name, external: false })),
          ...(externalGroupsByUser.get(u.id) ?? []).map(([group]) => ({ key: `g-${group}`, label: group, external: true })),
        ]
        if (!chips.length) return <span className="faint">未分配</span>
        const shown = chips.slice(0, 3)
        return (
          <span className="um-chips" title={chips.map((c) => c.label).join('、')}>
            {shown.map((c) => (
              <span
                key={c.key}
                className={`ui-tag${c.external ? ' um-chip-ext' : ''}`}
              >
                {c.label}
              </span>
            ))}
            {chips.length > shown.length && <span className="faint">+{chips.length - shown.length}</span>}
          </span>
        )
      },
    },
    {
      title: '流量',
      key: 'traffic',
      width: 144,
      responsive: ['md'],
      render: (_, u) => {
        if (u.traffic_quota && u.traffic_quota.limit > 0) {
          const q = u.traffic_quota
          return (
            <span className={`mono um-stack${q.exceeded ? ' um-quota-exceeded' : ''}`}>
              <span>{formatBytes(q.used)} / {formatBytes(q.limit)}</span>
              <small>{q.exceeded ? '已超额' : q.reset_day > 0 ? `每月 ${q.reset_day} 日` : '总量'}</small>
            </span>
          )
        }
        return (u.traffic_upload_30d ?? 0) + (u.traffic_download_30d ?? 0) > 0 ? (
          <span className="mono um-stack">
            <span>↓ {formatBytes(u.traffic_download_30d ?? 0)}</span>
            <small>↑ {formatBytes(u.traffic_upload_30d ?? 0)}</small>
          </span>
        ) : <span className="faint">—</span>
      },
    },
    {
      title: '最近活动',
      key: 'active',
      width: 150,
      responsive: ['lg'],
      render: (_, u) => {
        const active = lastActive(u)
        if (!active) return <span className="faint">—</span>
        return (
          <span className="um-stack" title={`${formatDateTime(active.at)}${active.ip ? ` · ${active.ip}` : ''}`}>
            <span>{relativeTime(active.at)}</span>
            <small>{active.what}</small>
          </span>
        )
      },
    },
    {
      title: <span className="sr-only">操作</span>,
      key: 'actions',
      width: 84,
      align: 'right',
      render: (_, u) => (
        <span className="ui-row-actions" onClick={(event) => event.stopPropagation()}>
          <Button
            size="small"
            type="text"
            icon={<Pencil className="size-3.5" />}
            title="编辑用户"
            aria-label={`编辑 ${u.email}`}
            onClick={() => setEditingUser(u)}
          />
          {u.role !== 'admin' ? (
            <Button
              size="small"
              type="text"
              className="um-detail-delete-btn"
              icon={<Trash2 className="size-3.5" />}
              title="删除用户"
              aria-label={`删除 ${u.email}`}
              onClick={() => removeUser(u)}
            />
          ) : (
            <span className="um-action-gap" aria-hidden="true">
              <Button size="small" type="text" tabIndex={-1} icon={<Trash2 className="size-3.5" />} />
            </span>
          )}
        </span>
      ),
    },
  ]

  const auxErrors = [
    nodesError ? `外部节点：${nodesError}` : '',
    serversError ? `服务器名称：${serversError}` : '',
  ].filter(Boolean)

  return (
    <>
      {!loadError && auxErrors.length > 0 && (
        <Alert
          className="request-state-alert request-state-stale"
          type="warning"
          showIcon
          message={<span className="request-state-msg"><b>节点信息加载失败</b><span>{auxErrors.join('；')}</span></span>}
          action={<Button size="small" type="text" onClick={() => { if (nodesError) loadNodes(); if (serversError) loadServers() }}>重试</Button>}
        />
      )}
      <RequestState loading={loading} error={loadError} hasData={users.length > 0} empty={!loading && !loadError && users.length === 0} emptyDescription="暂无用户" onRetry={load}>
        <Table<User>
          rowKey="id"
          className="um-table"
          rowClassName="um-clickable-row"
          onRow={(user) => ({ onClick: (event) => {
            if (event.defaultPrevented || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey || window.getSelection()?.toString()) return
            if ((event.target as HTMLElement).closest('button, a')) return
            navigate(`/admin/users/${user.id}`)
          } })}
          dataSource={users}
          columns={columns}
          scroll={{ x: 'max-content' }}
        />
      </RequestState>
      {editingUser && <UserAccountDialog user={editingUser} onClose={() => setEditingUser(null)} onSaved={savedUser} />}
    </>
  )
}
