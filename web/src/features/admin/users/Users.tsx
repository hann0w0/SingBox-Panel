import { useEffect, useMemo, useRef, useState } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import { Alert } from '../../../components/ui/alert'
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
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '../../../components/ui/table'
import { message } from '../../../components/ui/toast'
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
  const [deletingUser, setDeletingUser] = useState<User | null>(null)
  const [deleting, setDeleting] = useState(false)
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

  const confirmDeleteUser = async () => {
    if (!deletingUser) return
    setDeleting(true)
    try {
      await deleteUser(deletingUser.id)
      message.success('已删除用户')
      setDeletingUser(null)
      load()
    } catch (e) {
      message.error(errMsg(e))
    } finally {
      setDeleting(false)
    }
  }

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

  const auxErrors = [
    nodesError ? `外部节点：${nodesError}` : '',
    serversError ? `服务器名称：${serversError}` : '',
  ].filter(Boolean)

  return (
    <>
      {!loadError && auxErrors.length > 0 && (
        <Alert
          className="request-state-alert request-state-stale"
          variant="warning"
          showIcon
          action={
            <Button
              size="xs"
              variant="ghost"
              onClick={() => {
                if (nodesError) loadNodes()
                if (serversError) loadServers()
              }}
            >
              重试
            </Button>
          }
        >
          <span className="request-state-msg"><b>节点信息加载失败</b><span>{auxErrors.join('；')}</span></span>
        </Alert>
      )}
      <RequestState loading={loading} error={loadError} hasData={users.length > 0} empty={!loading && !loadError && users.length === 0} emptyDescription="暂无用户" onRetry={load}>
        <div className="um-table overflow-hidden rounded-[var(--app-radius)] border border-[var(--console-border)] bg-[var(--console-container)]">
          <Table>
            <TableHeader>
              <TableRow className="border-b border-[var(--console-border)] bg-[var(--console-surface)] hover:bg-[var(--console-surface)]">
                <TableHead className="h-10 px-4 text-xs font-medium text-[var(--console-muted)]">用户</TableHead>
                <TableHead className="hidden h-10 px-4 text-xs font-medium text-[var(--console-muted)] sm:table-cell">节点</TableHead>
                <TableHead className="hidden h-10 w-[144px] px-4 text-xs font-medium text-[var(--console-muted)] md:table-cell">流量</TableHead>
                <TableHead className="hidden h-10 w-[150px] px-4 text-xs font-medium text-[var(--console-muted)] lg:table-cell">最近活动</TableHead>
                <TableHead className="h-10 w-[84px] px-4 text-right text-xs font-medium text-[var(--console-muted)]">
                  <span className="sr-only">操作</span>
                </TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {users.map((u) => {
                // Panel nodes by server, external nodes by group; no per-node detail.
                const chips = [
                  ...(serverRefsByUser.get(u.id) ?? []).map((srv) => ({ key: `s-${srv.id}`, label: srv.name, external: false })),
                  ...(externalGroupsByUser.get(u.id) ?? []).map(([group]) => ({ key: `g-${group}`, label: group, external: true })),
                ]
                const shown = chips.slice(0, 3)
                const active = lastActive(u)
                return (
                  <TableRow
                    key={u.id}
                    className="um-clickable-row border-b border-[var(--console-border)] last:border-0 hover:bg-[var(--console-surface)]/70"
                    onClick={(event) => {
                      if (event.defaultPrevented || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey || window.getSelection()?.toString()) return
                      if ((event.target as HTMLElement).closest('button, a')) return
                      navigate(`/admin/users/${u.id}`)
                    }}
                  >
                    <TableCell className="px-4 py-3">
                      <span className="um-user">
                        <Link className="um-user-name um-user-link" to={`/admin/users/${u.id}`} aria-label={`管理 ${u.email}`} onClick={(event) => event.stopPropagation()}>{u.email}</Link>
                        {u.role === 'admin' ? <span className="ui-tag">管理员</span> : null}
                      </span>
                    </TableCell>
                    <TableCell className="hidden px-4 py-3 sm:table-cell">
                      {!chips.length ? (
                        <span className="faint">未分配</span>
                      ) : (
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
                      )}
                    </TableCell>
                    <TableCell className="hidden px-4 py-3 md:table-cell">
                      {u.traffic_quota && u.traffic_quota.limit > 0 ? (
                        <span className={`mono um-stack${u.traffic_quota.exceeded ? ' um-quota-exceeded' : ''}`}>
                          <span>{formatBytes(u.traffic_quota.used)} / {formatBytes(u.traffic_quota.limit)}</span>
                          <small>{u.traffic_quota.exceeded ? '已超额' : u.traffic_quota.reset_day > 0 ? `每月 ${u.traffic_quota.reset_day} 日` : '总量'}</small>
                        </span>
                      ) : (u.traffic_upload_30d ?? 0) + (u.traffic_download_30d ?? 0) > 0 ? (
                        <span className="mono um-stack">
                          <span>↓ {formatBytes(u.traffic_download_30d ?? 0)}</span>
                          <small>↑ {formatBytes(u.traffic_upload_30d ?? 0)}</small>
                        </span>
                      ) : (
                        <span className="faint">—</span>
                      )}
                    </TableCell>
                    <TableCell className="hidden px-4 py-3 lg:table-cell">
                      {!active ? (
                        <span className="faint">—</span>
                      ) : (
                        <span className="um-stack" title={`${formatDateTime(active.at)}${active.ip ? ` · ${active.ip}` : ''}`}>
                          <span>{relativeTime(active.at)}</span>
                          <small>{active.what}</small>
                        </span>
                      )}
                    </TableCell>
                    <TableCell className="px-4 py-3 text-right">
                      <span className="ui-row-actions inline-flex items-center justify-end gap-0.5" onClick={(event) => event.stopPropagation()}>
                        <Button
                          size="icon-sm"
                          variant="ghost"
                          className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                          title="编辑用户"
                          aria-label={`编辑 ${u.email}`}
                          onClick={() => setEditingUser(u)}
                        >
                          <Pencil className="size-3.5" />
                        </Button>
                        {u.role !== 'admin' ? (
                          <Button
                            size="icon-sm"
                            variant="ghost"
                            className="um-detail-delete-btn size-7 text-[var(--console-muted)] hover:text-[var(--console-error)]"
                            title="删除用户"
                            aria-label={`删除 ${u.email}`}
                            onClick={() => setDeletingUser(u)}
                          >
                            <Trash2 className="size-3.5" />
                          </Button>
                        ) : (
                          <span className="um-action-gap inline-block size-7" aria-hidden="true" />
                        )}
                      </span>
                    </TableCell>
                  </TableRow>
                )
              })}
            </TableBody>
          </Table>
        </div>
      </RequestState>
      {editingUser && <UserAccountDialog user={editingUser} onClose={() => setEditingUser(null)} onSaved={savedUser} />}
      <AlertDialog open={!!deletingUser} onOpenChange={(open) => { if (!open) setDeletingUser(null) }}>
        <AlertDialogContent className="rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] sm:max-w-[420px]">
          <AlertDialogHeader>
            <AlertDialogTitle className="text-[15px] font-semibold">删除用户</AlertDialogTitle>
            <AlertDialogDescription>
              {deletingUser ? `确认删除「${deletingUser.email}」？订阅和节点访问权限将失效，删除后无法恢复。` : ''}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel className="h-[34px] px-3.5 text-[13px]">取消</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              className="h-[34px] px-3.5 text-[13px]"
              disabled={deleting}
              onClick={(e) => {
                e.preventDefault()
                void confirmDeleteUser()
              }}
            >
              删除
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </>
  )
}
