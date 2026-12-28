import { useCallback, useEffect, useRef, useState } from 'react'
import { Link } from 'react-router-dom'
import { Pencil, Plus, Trash2 } from 'lucide-react'
import { PageHeader } from '../../../components/PageShell'
import { RequestState } from '../../../components/RequestState'
import { UpdateIntervalInput } from '../../../components/UpdateIntervalInput'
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
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '../../../components/ui/dialog'
import { Input } from '../../../components/ui/input'
import { Label } from '../../../components/ui/label'
import { Segmented } from '../../../components/ui/segmented'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '../../../components/ui/table'
import { message } from '../../../components/ui/toast'
import {
  createSharedRuleSet, deleteSharedRuleSet, errMsg, isCanceledRequest,
  listServers, listSharedRuleSets, updateSharedRuleSet,
} from '../../../lib/api'
import type { RuleSetBody } from '../../../lib/api'
import type { RuleSet, Server } from '../../../lib/types'
import {
  formatIntervalDuration,
  parseDurationToIntervalValue,
  validateUpdateInterval,
  type UpdateIntervalValue,
} from '../../../lib/updateInterval'
import '../../../styles/users.css'
import '../../../styles/rules.css'

function useIsMd() {
  const [isMd, setIsMd] = useState(() => window.innerWidth >= 768)
  useEffect(() => {
    const update = () => setIsMd(window.innerWidth >= 768)
    window.addEventListener('resize', update)
    return () => window.removeEventListener('resize', update)
  }, [])
  return isMd
}

interface RuleSetFormState {
  tag: string
  type: 'remote' | 'local'
  format: 'binary' | 'source'
  url: string
  path: string
  update_interval: UpdateIntervalValue
}

const DEFAULT_FORM: RuleSetFormState = {
  tag: '',
  type: 'remote',
  format: 'binary',
  url: '',
  path: '',
  update_interval: { amount: 1, unit: 'd' },
}

/** Panel-wide rule-set definitions shared by any number of servers. */
export default function RuleSetsPage() {
  const isMd = useIsMd()
  const [ruleSets, setRuleSets] = useState<RuleSet[]>([])
  const [servers, setServers] = useState<Server[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [editing, setEditing] = useState<RuleSet | null>(null)
  const [open, setOpen] = useState(false)
  const [saving, setSaving] = useState(false)
  const [formState, setFormState] = useState<RuleSetFormState>(DEFAULT_FORM)
  const [fieldErrors, setFieldErrors] = useState<Record<string, string>>({})
  const [deleting, setDeleting] = useState<RuleSet | null>(null)
  const [deletingBusy, setDeletingBusy] = useState(false)
  const loadRef = useRef<{ generation: number; controller: AbortController | null }>({ generation: 0, controller: null })

  const load = useCallback(() => {
    loadRef.current.controller?.abort()
    const controller = new AbortController()
    const generation = ++loadRef.current.generation
    loadRef.current.controller = controller
    setLoading(true)
    setError(null)
    Promise.all([listSharedRuleSets(controller.signal), listServers(controller.signal)])
      .then(([sets, hosts]) => {
        if (generation !== loadRef.current.generation) return
        setRuleSets(sets)
        setServers(hosts)
      })
      .catch((cause) => {
        if (generation === loadRef.current.generation && !isCanceledRequest(cause)) setError(errMsg(cause))
      })
      .finally(() => {
        if (generation === loadRef.current.generation) {
          loadRef.current.controller = null
          setLoading(false)
        }
      })
  }, [])

  useEffect(() => {
    load()
    return () => {
      loadRef.current.generation++
      loadRef.current.controller?.abort()
    }
  }, [load])

  const openCreate = () => {
    setEditing(null)
    setFormState(DEFAULT_FORM)
    setFieldErrors({})
    setOpen(true)
  }

  const openEdit = (rs: RuleSet) => {
    setEditing(rs)
    setFormState({
      tag: rs.tag,
      type: rs.type || 'remote',
      format: rs.format || 'binary',
      url: rs.url || '',
      path: rs.path || '',
      update_interval: parseDurationToIntervalValue(rs.update_interval, { amount: 1, unit: 'd' }),
    })
    setFieldErrors({})
    setOpen(true)
  }

  const clearFieldError = (key: string) => {
    setFieldErrors((prev) => {
      if (!(key in prev)) return prev
      const next = { ...prev }
      delete next[key]
      return next
    })
  }

  const submit = async (e?: React.FormEvent) => {
    e?.preventDefault()
    const errors: Record<string, string> = {}
    if (!formState.tag) {
      errors.tag = '请输入规则集标签'
    } else if (!/^[a-zA-Z0-9_-]+$/.test(formState.tag)) {
      errors.tag = '标签只能包含字母、数字、下划线与连字符'
    }

    if (formState.type === 'remote') {
      if (!formState.url.trim()) {
        errors.url = '请输入远程规则集下载 URL'
      } else if (!/^https?:\/\/\S+$/i.test(formState.url.trim())) {
        errors.url = '请输入有效的 http(s):// 地址'
      }
      const intervalErr = validateUpdateInterval(formState.update_interval, { minMinutes: 1, maxMinutes: 43200 })
      if (intervalErr) errors.update_interval = intervalErr
    } else if (!formState.path) {
      errors.path = '请输入服务器上的本地文件路径'
    }

    if (Object.keys(errors).length > 0) {
      setFieldErrors(errors)
      return
    }

    setSaving(true)
    try {
      const payload: RuleSetBody = formState.type === 'local'
        ? { tag: formState.tag, type: 'local', format: formState.format, path: formState.path }
        : {
            tag: formState.tag,
            type: 'remote',
            format: formState.format,
            url: formState.url,
            update_interval: formatIntervalDuration(formState.update_interval, '1d'),
          }
      if (editing) await updateSharedRuleSet(editing.id, payload)
      else await createSharedRuleSet(payload)
      setOpen(false)
      load()
    } catch (cause) {
      message.error(errMsg(cause))
    } finally {
      setSaving(false)
    }
  }

  const confirmDelete = async () => {
    if (!deleting) return
    setDeletingBusy(true)
    try {
      await deleteSharedRuleSet(deleting.id)
      setDeleting(null)
      load()
    } catch (cause) {
      message.error(errMsg(cause))
    } finally {
      setDeletingBusy(false)
    }
  }

  const serverReferences = (rs: RuleSet) => {
    const refs = (rs.server_ids ?? []).map((id) => ({ id, name: servers.find((server) => server.id === id)?.name ?? `#${id}` }))
    if (!refs.length) return <span className="faint">未引用</span>
    const visibleRefs = isMd ? refs.slice(0, 3) : refs
    return (
      <span className="nodes-ruleset-servers" title={refs.map((r) => r.name).join('、')}>
        {visibleRefs.map((ref) => (
          <Link key={ref.id} className="ui-tag ui-tag-link" to={`/admin/servers/${ref.id}/rules`}>{ref.name}</Link>
        ))}
        {refs.length > visibleRefs.length && <span className="faint">+{refs.length - visibleRefs.length}</span>}
      </span>
    )
  }

  const rowActions = (rs: RuleSet) => (
    <span className="ui-row-actions">
      <Button
        variant="ghost"
        size="icon-sm"
        className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
        aria-label={`编辑规则集 ${rs.tag}`}
        onClick={() => openEdit(rs)}
      >
        <Pencil className="size-3.5" />
      </Button>
      <Button
        variant="ghost"
        size="icon-sm"
        className="size-7 text-[var(--console-muted)] hover:text-[var(--console-error)]"
        aria-label={`删除规则集 ${rs.tag}`}
        onClick={() => setDeleting(rs)}
      >
        <Trash2 className="size-3.5" />
      </Button>
    </span>
  )

  return (
    <div className="um-page rs-page">
      <PageHeader
        title="规则"
        actions={
          <Button className="h-[34px] gap-1.5 px-3 text-[13px]" onClick={openCreate}>
            <Plus className="size-3.5" />
            新增规则集
          </Button>
        }
      />
      <RequestState loading={loading} error={error} hasData={ruleSets.length > 0} empty={!loading && !error && ruleSets.length === 0} emptyDescription="暂无规则集" onRetry={load}>
        {isMd ? (
          <div className="overflow-hidden rounded-[var(--app-radius)] border border-[var(--console-border)] bg-[var(--console-container)]">
            <Table className="rs-table">
              <TableHeader>
                <TableRow className="border-b border-[var(--console-border)] bg-[var(--console-surface)] hover:bg-[var(--console-surface)]">
                  <TableHead className="h-10 px-4 text-xs font-medium text-[var(--console-muted)]">标签</TableHead>
                  <TableHead className="h-10 w-[90px] px-4 text-xs font-medium text-[var(--console-muted)]">类型</TableHead>
                  <TableHead className="h-10 w-[90px] px-4 text-xs font-medium text-[var(--console-muted)]">格式</TableHead>
                  <TableHead className="h-10 px-4 text-xs font-medium text-[var(--console-muted)]">服务器</TableHead>
                  <TableHead className="h-10 w-[96px] px-4 text-right text-xs font-medium text-[var(--console-muted)]">
                    <span className="sr-only">操作</span>
                  </TableHead>
                </TableRow>
              </TableHeader>
              <TableBody>
                {ruleSets.map((rs) => (
                  <TableRow key={rs.id} className="border-b border-[var(--console-border)] last:border-0 hover:bg-[var(--console-surface)]/70">
                    <TableCell className="px-4 py-3">
                      <span className="um-strong">{rs.tag}</span>
                    </TableCell>
                    <TableCell className="px-4 py-3">
                      <span className="ui-tag">{rs.type === 'local' ? '本地' : '远程'}</span>
                    </TableCell>
                    <TableCell className="px-4 py-3">
                      <span className="mono">{rs.format === 'source' ? 'JSON' : 'SRS'}</span>
                    </TableCell>
                    <TableCell className="px-4 py-3">{serverReferences(rs)}</TableCell>
                    <TableCell className="px-4 py-3 text-right">{rowActions(rs)}</TableCell>
                  </TableRow>
                ))}
              </TableBody>
            </Table>
          </div>
        ) : (
          <ul className="ui-card rs-list" aria-label="规则集">
            {ruleSets.map((rs) => (
              <li key={rs.id} className="rs-list-item">
                <div className="rs-list-main">
                  <strong className="um-strong rs-list-tag">{rs.tag}</strong>
                  <div className="rs-list-meta">
                    <span className="ui-tag">{rs.type === 'local' ? '本地' : '远程'}</span>
                    <span className="mono">{rs.format === 'source' ? 'JSON' : 'SRS'}</span>
                  </div>
                </div>
                {rowActions(rs)}
                <div className="rs-list-servers" role="group" aria-label="引用服务器">{serverReferences(rs)}</div>
              </li>
            ))}
          </ul>
        )}
      </RequestState>

      <Dialog open={open} onOpenChange={setOpen}>
        <DialogContent className="gap-5 rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] p-6 sm:max-w-[440px]">
          <DialogHeader>
            <DialogTitle className="text-[15px] font-semibold">{editing ? '编辑规则集' : '新增规则集'}</DialogTitle>
          </DialogHeader>
          <form onSubmit={(e) => void submit(e)} className="grid gap-4">
            <div className="grid gap-1.5">
              <Label htmlFor="rs-tag" className="text-xs text-[var(--console-muted)]">标签</Label>
              <Input
                id="rs-tag"
                className="h-[34px]"
                value={formState.tag}
                aria-invalid={Boolean(fieldErrors.tag)}
                onChange={(e) => {
                  setFormState((prev) => ({ ...prev, tag: e.target.value }))
                  clearFieldError('tag')
                }}
              />
              {fieldErrors.tag ? <p className="text-xs text-[var(--console-error)]">{fieldErrors.tag}</p> : null}
            </div>

            <div className="grid grid-cols-2 gap-3">
              <div className="grid gap-1.5">
                <Label>类型</Label>
                <Segmented<'remote' | 'local'>
                  block
                  value={formState.type}
                  onChange={(type) => {
                    setFormState((prev) => ({ ...prev, type }))
                    clearFieldError('url')
                    clearFieldError('path')
                    clearFieldError('update_interval')
                  }}
                  options={[{ value: 'remote', label: '远程' }, { value: 'local', label: '本地' }]}
                />
              </div>

              <div className="grid gap-1.5">
                <Label>格式</Label>
                <Segmented<'binary' | 'source'>
                  block
                  value={formState.format}
                  onChange={(format) => setFormState((prev) => ({ ...prev, format }))}
                  options={[{ value: 'binary', label: 'SRS' }, { value: 'source', label: 'JSON' }]}
                />
              </div>
            </div>

            {formState.type === 'remote' ? (
              <>
                <div className="grid gap-1.5">
                  <Label htmlFor="rs-url" className="text-xs text-[var(--console-muted)]">URL</Label>
                  <Input
                    id="rs-url"
                    className="h-[34px]"
                    value={formState.url}
                    aria-invalid={Boolean(fieldErrors.url)}
                    onChange={(e) => {
                      setFormState((prev) => ({ ...prev, url: e.target.value }))
                      clearFieldError('url')
                    }}
                  />
                  {fieldErrors.url ? <p className="text-xs text-[var(--console-error)]">{fieldErrors.url}</p> : null}
                </div>

                <div className="grid gap-1.5">
                  <Label htmlFor="rs-interval" className="text-xs text-[var(--console-muted)]">更新间隔</Label>
                  <UpdateIntervalInput
                    id="rs-interval"
                    maxMinutes={43200}
                    value={formState.update_interval}
                    onChange={(update_interval) => {
                      setFormState((prev) => ({ ...prev, update_interval }))
                      clearFieldError('update_interval')
                    }}
                  />
                  {fieldErrors.update_interval ? (
                    <p className="text-xs text-[var(--console-error)]">{fieldErrors.update_interval}</p>
                  ) : null}
                </div>
              </>
            ) : (
              <div className="grid gap-1.5">
                <Label htmlFor="rs-path" className="text-xs text-[var(--console-muted)]">路径</Label>
                <Input
                  id="rs-path"
                  className="h-[34px]"
                  value={formState.path}
                  aria-invalid={Boolean(fieldErrors.path)}
                  onChange={(e) => {
                    setFormState((prev) => ({ ...prev, path: e.target.value }))
                    clearFieldError('path')
                  }}
                />
                {fieldErrors.path ? <p className="text-xs text-[var(--console-error)]">{fieldErrors.path}</p> : null}
              </div>
            )}

            <DialogFooter className="pt-2">
              <Button type="button" variant="outline" className="h-[34px] px-3 text-[13px]" onClick={() => setOpen(false)}>
                取消
              </Button>
              <Button type="submit" className="h-[34px] px-4 text-[13px]" loading={saving}>
                确定
              </Button>
            </DialogFooter>
          </form>
        </DialogContent>
      </Dialog>

      <AlertDialog open={Boolean(deleting)} onOpenChange={(next) => { if (!next) setDeleting(null) }}>
        <AlertDialogContent className="rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)]">
          <AlertDialogHeader>
            <AlertDialogTitle>删除规则集</AlertDialogTitle>
            <AlertDialogDescription>
              {deleting ? `确认删除「${deleting.tag}」？` : ''}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel disabled={deletingBusy}>取消</AlertDialogCancel>
            <AlertDialogAction
              variant="destructive"
              disabled={deletingBusy}
              onClick={(e) => {
                e.preventDefault()
                void confirmDelete()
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
