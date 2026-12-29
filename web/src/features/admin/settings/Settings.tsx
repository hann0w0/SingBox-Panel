import { type ReactNode, useEffect, useId, useRef, useState } from 'react'
import {
  ArrowUpCircle,
  Check,
  Clock,
  Copy,
  Database,
  Download,
  FileArchive,
  Link,
  RefreshCw,
  Tag,
  Trash2,
  UploadCloud,
  X,
} from 'lucide-react'
import { PageHeader, Pills, Status } from '../../../components/PageShell'
import { RequestState } from '../../../components/RequestState'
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
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '../../../components/ui/select'
import { message } from '../../../components/ui/toast'
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '../../../components/ui/tooltip'
import {
  deleteOneDriveBackup,
  downloadBackup,
  downloadOneDriveBackup,
  errMsg,
  getMaintenanceInfo,
  getOneDriveStatus,
  isCanceledRequest,
  listPanelReleases,
  pollOneDriveAuth,
  restoreBackup,
  restoreOneDriveBackup,
  selfUpdate,
  startOneDriveAuth,
  syncOneDriveBackup,
  type MaintenanceInfo,
  type OneDriveAuthStart,
  type OneDriveStatus,
  type PanelRelease,
} from '../../../lib/api'
import { updateFailureMessage, updateRestartCompleted } from '../../../lib/maintenanceUpdate'
import { useAuth } from '../../../lib/store'
import { formatDateCN, formatDateTime } from '../../../lib/time'
import { cn, copyToClipboard, formatDuration } from '../../../lib/util'
import MonitorSettingsPanel from './MonitorSettingsPanel'
import NotificationSettingsPanel from './NotificationSettingsPanel'
import PanelLogsPanel from './PanelLogsPanel'
import '../../../styles/settings-user.css'

// Orders vMAJOR.MINOR.PATCH tags, placing standard pre-releases (alpha/beta/rc/pre)
// before their final release while treating unparsable or non-prerelease suffixes equal.
export function compareVersions(a: string, b: string): number {
  const parse = (raw: string) => {
    const clean = raw.trim().replace(/^v/, '').split('+', 1)[0]
    const dash = clean.indexOf('-')
    const ver = dash >= 0 ? clean.slice(0, dash) : clean
    const pre = dash >= 0 ? clean.slice(dash + 1) : ''
    const parts = ver.split('.')
    if (parts.length !== 3) return null
    const nums = parts.map((p) => (/^\d+$/.test(p) ? Number(p) : NaN))
    if (nums.some((n) => !Number.isFinite(n))) return null
    return { nums, pre }
  }
  const isPre = (pre: string) => /^(alpha|beta|rc|pre)($|[.-]|\d)/i.test(pre.trim())
  const pa = parse(a), pb = parse(b)
  if (!pa || !pb) return 0
  for (let i = 0; i < 3; i++) if (pa.nums[i] !== pb.nums[i]) return pa.nums[i] > pb.nums[i] ? 1 : -1
  const preA = isPre(pa.pre), preB = isPre(pb.pre)
  if (!preA && !preB) return 0
  if (preA && !preB) return pb.pre === '' ? -1 : 0
  if (!preA && preB) return pa.pre === '' ? 1 : 0
  const ta = pa.pre.toLowerCase().split(/[.-]/).filter(Boolean)
  const tb = pb.pre.toLowerCase().split(/[.-]/).filter(Boolean)
  for (let i = 0; i < Math.min(ta.length, tb.length); i++) {
    if (ta[i] === tb[i]) continue
    if (/^\d+$/.test(ta[i]) && /^\d+$/.test(tb[i])) return Number(ta[i]) > Number(tb[i]) ? 1 : -1
    return ta[i] > tb[i] ? 1 : -1
  }
  return ta.length === tb.length ? 0 : ta.length > tb.length ? 1 : -1
}

type SettingsView = 'general' | 'backup' | 'logs'
const VIEWS = [
  { key: 'general', label: '通用' },
  { key: 'backup', label: '备份' },
  { key: 'logs', label: '日志' },
]

interface ConfirmState {
  title: string
  description: ReactNode
  okText: string
  danger?: boolean
  onConfirm: () => Promise<void>
}

export default function Settings() {
  const [view, setView] = useState<SettingsView>('general')
  const [info, setInfo] = useState<MaintenanceInfo | null>(null)
  const [infoError, setInfoError] = useState<string | null>(null)
  const dockerDeployment = info?.deployment === 'docker'
  const [loading, setLoading] = useState(false)
  const [updating, setUpdating] = useState(false)
  const [releases, setReleases] = useState<PanelRelease[] | null>(null)
  const [releasesLoading, setReleasesLoading] = useState(false)
  const [releasesError, setReleasesError] = useState<string | null>(null)
  const [pickedVersion, setPickedVersion] = useState<string>()
  const [backing, setBacking] = useState(false)
  const [restoring, setRestoring] = useState(false)
  const [restoreFile, setRestoreFile] = useState<File | null>(null)
  const [restoreDragging, setRestoreDragging] = useState(false)
  const restoreInputId = useId()
  const [cloud, setCloud] = useState<OneDriveStatus | null>(null)
  const [cloudLoadError, setCloudLoadError] = useState<string | null>(null)
  const [cloudLoading, setCloudLoading] = useState(false)
  const [cloudSyncing, setCloudSyncing] = useState(false)
  const [cloudRestoringId, setCloudRestoringId] = useState<string | null>(null)
  const [authPending, setAuthPending] = useState<OneDriveAuthStart | null>(null)
  const [copiedAuthCode, setCopiedAuthCode] = useState(false)
  const [confirmState, setConfirmState] = useState<ConfirmState | null>(null)
  const [confirmBusy, setConfirmBusy] = useState(false)
  const authTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const authAbort = useRef<AbortController | null>(null)
  const authGeneration = useRef(0)
  const restartTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const restartAbort = useRef<AbortController | null>(null)
  const restartGeneration = useRef(0)
  const redirectTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const copyTimer = useRef<ReturnType<typeof setTimeout> | null>(null)
  const infoLoadRef = useRef<{ generation: number; controller: AbortController | null }>({ generation: 0, controller: null })
  const cloudLoadRef = useRef<{ generation: number; controller: AbortController | null }>({ generation: 0, controller: null })
  const restoreOperationRef = useRef(false)

  const load = (refresh = false) => {
    infoLoadRef.current.controller?.abort()
    const controller = new AbortController()
    const generation = ++infoLoadRef.current.generation
    infoLoadRef.current.controller = controller
    setLoading(true)
    setInfoError(null)
    getMaintenanceInfo(controller.signal, refresh)
      .then((next) => {
        if (generation === infoLoadRef.current.generation) {
          setInfo(next)
          setInfoError(null)
        }
      })
      .catch((e) => {
        if (generation === infoLoadRef.current.generation && !isCanceledRequest(e)) {
          setInfoError(errMsg(e))
        }
      })
      .finally(() => {
        if (generation === infoLoadRef.current.generation) {
          infoLoadRef.current.controller = null
          setLoading(false)
        }
      })
  }

  const loadCloud = async () => {
    cloudLoadRef.current.controller?.abort()
    const controller = new AbortController()
    const generation = ++cloudLoadRef.current.generation
    cloudLoadRef.current.controller = controller
    setCloudLoading(true)
    setCloudLoadError(null)
    try {
      const status = await getOneDriveStatus(controller.signal)
      if (generation !== cloudLoadRef.current.generation) return
      setCloud(status)
      setCloudLoadError(null)
    } catch (e) {
      if (generation === cloudLoadRef.current.generation && !isCanceledRequest(e)) {
        setCloudLoadError(errMsg(e))
      }
    } finally {
      if (generation === cloudLoadRef.current.generation) {
        cloudLoadRef.current.controller = null
        setCloudLoading(false)
      }
    }
  }

  useEffect(() => {
    load()
    loadCloud()
    return () => {
      authGeneration.current += 1
      if (authTimer.current) clearTimeout(authTimer.current)
      authAbort.current?.abort()
      restartGeneration.current += 1
      if (restartTimer.current) clearTimeout(restartTimer.current)
      restartAbort.current?.abort()
      if (redirectTimer.current) clearTimeout(redirectTimer.current)
      if (copyTimer.current) clearTimeout(copyTimer.current)
      infoLoadRef.current.generation += 1
      infoLoadRef.current.controller?.abort()
      cloudLoadRef.current.generation += 1
      cloudLoadRef.current.controller?.abort()
    }
  }, [])

  const runConfirm = async () => {
    if (!confirmState) return
    setConfirmBusy(true)
    try {
      await confirmState.onConfirm()
      setConfirmState(null)
    } finally {
      setConfirmBusy(false)
    }
  }

  const doBackup = () => {
    setBacking(true)
    downloadBackup()
      .then(() => message.success('备份已开始下载'))
      .catch((e) => message.error(errMsg(e)))
      .finally(() => setBacking(false))
  }

  const pollCloudAuth = (sessionID: string, delaySeconds: number, generation: number) => {
    if (generation !== authGeneration.current) return
    authTimer.current = setTimeout(async () => {
      if (generation !== authGeneration.current) return
      const controller = new AbortController()
      authAbort.current = controller
      try {
        const result = await pollOneDriveAuth(sessionID, controller.signal)
        if (generation !== authGeneration.current) return
        if (result.status === 'connected') {
          setAuthPending(null)
          message.success('OneDrive 已连接')
          void loadCloud()
          return
        }
        pollCloudAuth(sessionID, result.interval || delaySeconds, generation)
      } catch (e) {
        if (controller.signal.aborted || generation !== authGeneration.current) return
        setAuthPending(null)
        message.error(errMsg(e))
      } finally {
        if (authAbort.current === controller) authAbort.current = null
      }
    }, Math.max(delaySeconds, 3) * 1000)
  }

  const doConnectCloud = async () => {
    authGeneration.current += 1
    const generation = authGeneration.current
    if (authTimer.current) clearTimeout(authTimer.current)
    authTimer.current = null
    authAbort.current?.abort()
    const controller = new AbortController()
    authAbort.current = controller
    setCloudLoading(true)
    try {
      const auth = await startOneDriveAuth(controller.signal)
      if (generation !== authGeneration.current) return
      const target = auth.verification_uri_complete || auth.verification_uri
      let parsedTarget: URL | null = null
      try {
        parsedTarget = new URL(target)
      } catch {
        parsedTarget = null
      }
      if (!parsedTarget || parsedTarget.protocol !== 'https:') {
        throw new Error('OneDrive 授权地址无效')
      }
      setAuthPending(auth)
      window.open(target, '_blank', 'noopener,noreferrer')
      pollCloudAuth(auth.session_id, auth.interval || 5, generation)
    } catch (e) {
      if (controller.signal.aborted || generation !== authGeneration.current) return
      message.error(errMsg(e))
    } finally {
      if (authAbort.current === controller) authAbort.current = null
      if (generation === authGeneration.current) setCloudLoading(false)
    }
  }

  const doCopyAuthCode = async (code: string) => {
    try {
      await copyToClipboard(code)
      setCopiedAuthCode(true)
      message.success('已复制验证码')
      if (copyTimer.current) clearTimeout(copyTimer.current)
      copyTimer.current = setTimeout(() => setCopiedAuthCode(false), 1800)
    } catch (e) {
      message.error(errMsg(e))
    }
  }

  const doCloudSync = async () => {
    setCloudSyncing(true)
    try {
      const result = await syncOneDriveBackup()
      message.success(result.message)
      void loadCloud()
    } catch (e) {
      message.error(errMsg(e))
      void loadCloud()
    } finally {
      setCloudSyncing(false)
    }
  }

  const doCloudDownload = async (id: string, name: string) => {
    try {
      await downloadOneDriveBackup(id, name)
    } catch (e) {
      message.error(errMsg(e))
    }
  }

  const requestCloudDelete = (id: string) => {
    setConfirmState({
      title: '删除这份云端备份？',
      description: '删除后该云端备份文件将被移除。',
      okText: '删除',
      danger: true,
      onConfirm: async () => {
        try {
          await deleteOneDriveBackup(id)
          message.success('云端备份已删除')
          void loadCloud()
        } catch (e) {
          message.error(errMsg(e))
        }
      },
    })
  }

  const doCloudRestore = (id: string, name: string) => {
    setConfirmState({
      title: '从 OneDrive 恢复备份',
      description: <>将用 <b>{name}</b> 覆盖全部数据，完成后面板重启。</>,
      okText: '确认恢复',
      danger: true,
      onConfirm: async () => {
        if (restoreOperationRef.current) return
        restoreOperationRef.current = true
        setCloudRestoringId(id)
        let restarting = false
        try {
          const result = await restoreOneDriveBackup(id)
          restarting = result.restarting
          message.success(result.message)
          if (result.restarting) {
            if (redirectTimer.current) clearTimeout(redirectTimer.current)
            redirectTimer.current = setTimeout(() => {
              useAuth.getState().logout()
              location.href = '/login'
            }, 3500)
          }
        } catch (e) {
          message.error(errMsg(e))
        } finally {
          // A successful restore is intentionally terminal for this page. Keep
          // every restore control disabled until the process restarts and the
          // redirect runs, preventing a second restore against a changing DB.
          if (!restarting) {
            restoreOperationRef.current = false
            setCloudRestoringId(null)
          }
        }
      },
    })
  }

  const formatBackupSize = (size: number) => {
    if (size < 1024 * 1024) return `${Math.max(1, Math.round(size / 1024))} KB`
    return `${(size / 1024 / 1024).toFixed(1)} MB`
  }

  const selectRestoreFiles = (files: FileList | null) => {
    if (restoring || cloudRestoringId !== null || !files || files.length === 0) return
    setRestoreFile(files[0])
  }

  const doRestore = () => {
    const file = restoreFile
    if (!file) {
      message.warning('请先选择备份文件')
      return
    }
    setConfirmState({
      title: '恢复备份',
      description: <>将用 <b>{file.name}</b> 覆盖全部数据，完成后需重新登录。</>,
      okText: '确认恢复',
      danger: true,
      onConfirm: async () => {
        if (restoreOperationRef.current) return
        restoreOperationRef.current = true
        setRestoring(true)
        try {
          const r = await restoreBackup(file)
          message.success(r.message)
          setRestoreFile(null)
          if (r.restarting) {
            // The panel exits and systemd restarts it against the restored DB.
            // Sessions are only preserved if the imported jwt_secret was applied;
            // either way, send the admin back to login after a short wait.
            if (redirectTimer.current) clearTimeout(redirectTimer.current)
            redirectTimer.current = setTimeout(() => {
              useAuth.getState().logout()
              location.href = '/login'
            }, 3500)
          } else {
            restoreOperationRef.current = false
            setRestoring(false)
          }
        } catch (e) {
          message.error(errMsg(e))
          restoreOperationRef.current = false
          setRestoring(false)
        }
      },
    })
  }

  const releasesRequest = useRef<{ generation: number; controller: AbortController | null }>({ generation: 0, controller: null })
  const loadReleases = (refresh = false) => {
    releasesRequest.current.controller?.abort()
    const controller = new AbortController()
    const generation = ++releasesRequest.current.generation
    releasesRequest.current.controller = controller
    setReleasesLoading(true)
    setReleasesError(null)
    listPanelReleases(controller.signal, refresh)
      .then((list) => {
        if (generation === releasesRequest.current.generation) {
          setReleases(list)
          setReleasesError(null)
        }
      })
      .catch((e) => {
        if (generation === releasesRequest.current.generation && !controller.signal.aborted && !isCanceledRequest(e)) {
          setReleasesError(errMsg(e))
        }
      })
      .finally(() => { if (generation === releasesRequest.current.generation) setReleasesLoading(false) })
  }
  useEffect(() => () => {
    releasesRequest.current.generation++
    releasesRequest.current.controller?.abort()
  }, [])
  useEffect(() => {
    if (view === 'general' && info && !dockerDeployment && releases === null && !releasesLoading) loadReleases()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, !!info, dockerDeployment])

  // Installs any published release: newer = update, same = reinstall, older = rollback.
  const installVersion = (target: string) => {
    const current = info?.current_version
    if (!target || !current) return
    const order = compareVersions(target, current)
    const same = target.replace(/^v/, '') === current.replace(/^v/, '')
    // Equal version numbers with a different tag (e.g. a pre-release) are not a
    // safe upgrade either, so they take the rollback path.
    const rollback = !same && order <= 0
    const force = same || rollback
    const title = same ? '重新安装当前版本' : rollback ? `回退到 ${target}` : `更新到 ${target}`
    setConfirmState({
      title,
      okText: same ? '重新安装' : rollback ? '回退' : '开始更新',
      danger: rollback,
      description: rollback
        ? <><span className="mono">{current}</span> → <b className="mono">{target}</b>。会先自动备份当前数据。</>
        : <><span className="mono">{current}</span> → <b className="mono">{target}</b>，期间面板中断数秒。</>,
      onConfirm: async () => {
        setUpdating(true)
        try {
          const before = await getMaintenanceInfo()
          if (same && !before.instance_id) throw new Error('当前面板尚不支持确认同版本重装，请先更新面板')
          const r = await selfUpdate(target, force)
          if (!r.updated) {
            message.info(r.message)
            setUpdating(false)
            return
          }
          message.success(r.message)
          if (same && !r.operation_id) throw new Error('无法确认重装结果，请稍后刷新页面检查状态')
          waitForRestart(target, before, r.operation_id)
        } catch (e) {
          message.error(errMsg(e))
          setUpdating(false)
        }
      },
    })
  }
  const doUpdate = (force = false) => {
    const target = force ? info?.current_version : info?.latest_version
    if (target) installVersion(target)
  }

  // A same-version reinstall is complete only after a different panel process
  // is serving the target version. Its brief downtime may fall between polls.
  const waitForRestart = (target: string, before: MaintenanceInfo, operationID?: string) => {
    if (restartTimer.current) clearTimeout(restartTimer.current)
    restartTimer.current = null
    restartAbort.current?.abort()
    restartAbort.current = null
    const generation = ++restartGeneration.current
    let tries = 0
    const poll = () => {
      if (generation !== restartGeneration.current) return
      restartTimer.current = setTimeout(async () => {
        restartTimer.current = null
        if (generation !== restartGeneration.current) return
        tries += 1
        const controller = new AbortController()
        restartAbort.current = controller
        const requestTimeout = setTimeout(() => controller.abort(), 5000)
        let complete = false
        try {
          const fresh = await getMaintenanceInfo(controller.signal)
          if (generation !== restartGeneration.current) return
          const failure = updateFailureMessage(fresh, operationID)
          if (failure) {
            complete = true
            setInfo(fresh)
            setUpdating(false)
            message.error(failure)
          } else if (updateRestartCompleted(before, fresh, target, operationID)) {
            complete = true
            setInfo(fresh)
            setUpdating(false)
            message.success('面板已更新并重启完成')
            location.reload()
          }
        } catch {
          // still restarting; schedule another attempt after this one finishes
        } finally {
          clearTimeout(requestTimeout)
          if (restartAbort.current === controller) restartAbort.current = null
        }
        if (generation !== restartGeneration.current || complete) return
        if (tries >= 30) {
          setUpdating(false)
          message.warning('更新可能仍在进行，请稍后刷新页面确认版本')
          return
        }
        poll()
      }, 2000)
    }
    poll()
  }

  const cloudError = cloud?.connected ? (cloud.last_error || cloud.cloud_error) : undefined
  const authLink = authPending ? (authPending.verification_uri_complete || authPending.verification_uri) : ''

  const versionView = (
    <div className="ui-card settings-card settings-ver-card">
      <div className="settings-ver-head">
        <b>系统版本</b>
        <div className="settings-actions">
          {info?.has_update && <Status tone="warn">可更新</Status>}
          {info && !info.has_update && info.source_has_update && <Status tone="warn">有新提交</Status>}
          {info && !info.has_update && !info.source_has_update && info.latest_version && <Status tone="ok">已是最新</Status>}
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
            aria-label="检查更新"
            disabled={loading}
            onClick={() => {
              load(true)
              if (!dockerDeployment) loadReleases(true)
            }}
          >
            <RefreshCw className={`size-3.5${loading ? ' animate-spin' : ''}`} />
          </Button>
        </div>
      </div>

      {infoError && !info ? (
        <Alert
          variant="destructive"
          showIcon
          action={
            <Button type="button" size="sm" variant="ghost" onClick={() => load()}>
              重试
            </Button>
          }
        >
          <div className="font-medium">加载失败</div>
          <div className="text-[var(--console-muted)]">{infoError}</div>
        </Alert>
      ) : (
        <>
          <div className="settings-ver-tiles">
            <div className="settings-ver-tile">
              <span className="settings-ver-tile-k"><Tag size={13} />当前版本</span>
              <div className="settings-ver-tile-v mono">
                {info?.current_version || '—'}
                {dockerDeployment && <span className="ui-tag">Docker</span>}
              </div>
            </div>
            <div className="settings-ver-tile">
              <span className="settings-ver-tile-k"><ArrowUpCircle size={13} />最新版本</span>
              <div className="settings-ver-tile-v mono">{info?.latest_version || '—'}</div>
            </div>
            <div className="settings-ver-tile">
              <span className="settings-ver-tile-k"><Database size={13} />数据库</span>
              <div className="settings-ver-tile-v mono">{info?.db_driver || '—'}</div>
            </div>
            <div className="settings-ver-tile">
              <span className="settings-ver-tile-k"><Clock size={13} />已运行</span>
              <div className="settings-ver-tile-v">{info ? formatDuration(info.uptime_seconds) : '—'}</div>
            </div>
          </div>

          {info && !info.has_update && !info.latest_version && info.latest_error && (
            <div className="settings-ver-note">{info.latest_error}</div>
          )}

          {dockerDeployment ? (
            <div className="settings-ver-foot">
              <Alert variant="info" showIcon>
                <div className="font-medium">通过 Docker 更新面板</div>
                <div className="text-[var(--console-muted)]">
                  {info?.update_reason || '更新镜像并重建容器即可升级。请保留数据卷，并在升级前下载备份。'}
                </div>
              </Alert>
            </div>
          ) : (
            <div className="settings-ver-foot settings-release-picker">
              <span className="settings-release-label">安装指定版本</span>
              <div className="settings-actions">
                <Select
                  value={pickedVersion || undefined}
                  onValueChange={setPickedVersion}
                  disabled={!info || releasesLoading}
                  onOpenChange={(open) => { if (open && releasesError) loadReleases(true) }}
                >
                  <SelectTrigger
                    aria-label="选择版本"
                    className="h-[34px] min-w-[220px] max-md:min-w-0 max-md:flex-1"
                  >
                    <SelectValue placeholder={releasesLoading ? '加载中…' : releasesError ? '获取失败' : '选择版本'} />
                  </SelectTrigger>
                  <SelectContent position="popper">
                    {(releases ?? []).map((r) => (
                      <SelectItem key={r.version} value={r.version}>
                        <span className="settings-release-option">
                          <span className="mono">{r.version}</span>
                          {r.current && <span className="ui-tag">当前</span>}
                          {r.prerelease && <span className="ui-tag">预发布</span>}
                          {r.published_at && <span className="faint">{formatDateCN(r.published_at)}</span>}
                        </span>
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
                <Button
                  type="button"
                  variant="outline"
                  className="h-[34px] px-3.5 text-[13px]"
                  disabled={!info || !pickedVersion || !info.update_supported}
                  title={!info || info.update_supported ? undefined : (info.update_reason || '当前环境不支持在线更新')}
                  loading={updating}
                  onClick={() => pickedVersion && installVersion(pickedVersion)}
                >
                  {pickedVersion && info?.current_version && pickedVersion.replace(/^v/, '') !== info.current_version.replace(/^v/, '') && compareVersions(pickedVersion, info.current_version) <= 0 ? '回退' : '安装'}
                </Button>
                {info?.has_update ? (
                  <Button
                    type="button"
                    className="h-[34px] px-3.5 text-[13px]"
                    loading={updating}
                    disabled={!info.update_supported}
                    title={info.update_supported ? undefined : (info.update_reason || '当前环境不支持在线更新')}
                    onClick={() => doUpdate()}
                  >
                    立即更新
                  </Button>
                ) : (
                  <Button
                    type="button"
                    variant="outline"
                    className="h-[34px] px-3.5 text-[13px]"
                    loading={updating}
                    disabled={!info || !info.update_supported || !info.reinstall_supported}
                    title={!info || info.update_supported ? undefined : (info.update_reason || '当前环境不支持在线更新')}
                    onClick={() => doUpdate(true)}
                  >
                    重新安装
                  </Button>
                )}
              </div>
              {releasesError && (
                <Alert
                  className="settings-release-error"
                  variant="destructive"
                  showIcon
                  action={
                    <Button
                      type="button"
                      size="sm"
                      variant="ghost"
                      loading={releasesLoading}
                      onClick={() => loadReleases(true)}
                    >
                      重试
                    </Button>
                  }
                >
                  {releasesError}
                </Alert>
              )}
            </div>
          )}
        </>
      )}
    </div>
  )

  const cloudBackupView = (
    <div className="settings-cloud-block">
      <RequestState loading={cloudLoading && !cloud} error={cloudLoadError} hasData={!!cloud} onRetry={() => void loadCloud()}>
        <div className="ui-card settings-card settings-rows">
          <div className="settings-row">
            <div className="settings-row-main">
              <b>OneDrive</b>
              {cloud?.connected ? <Status tone="ok">已连接</Status> : <Status>未连接</Status>}
              {cloud?.connected && cloud.last_sync_at && (
                <span className="settings-row-meta">
                  {formatDateTime(cloud.last_sync_at)}
                </span>
              )}
            </div>
            <div className="settings-actions">
              <Button
                type="button"
                variant={cloud?.connected ? 'outline' : 'default'}
                className="h-[34px] px-3.5 text-[13px]"
                onClick={() => void doConnectCloud()}
                loading={cloudLoading}
              >
                {cloud?.connected ? '重新连接' : '连接'}
              </Button>
              {cloud?.connected && (
                <Button
                  type="button"
                  className="h-[34px] px-3.5 text-[13px]"
                  loading={cloudSyncing}
                  onClick={() => void doCloudSync()}
                >
                  立即同步
                </Button>
              )}
            </div>
          </div>
          {authPending && (
            <div className="settings-row settings-auth">
              <div className="settings-row-main">
                <b>验证码</b>
                <span className="inline-flex items-center gap-1.5">
                  <span className="settings-auth-code mono">{authPending.user_code}</span>
                  <Button
                    type="button"
                    variant="ghost"
                    size="icon-sm"
                    className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                    aria-label="复制验证码"
                    onClick={() => void doCopyAuthCode(authPending.user_code)}
                  >
                    {copiedAuthCode ? <Check className="size-3.5 text-[var(--console-success)]" /> : <Copy className="size-3.5" />}
                  </Button>
                </span>
              </div>
              <div className="settings-actions">
                <Button type="button" variant="outline" className="h-[34px] gap-1.5 px-3 text-[13px]" asChild>
                  <a href={authLink} target="_blank" rel="noreferrer">
                    <Link className="size-3.5" />
                    打开授权页面
                  </a>
                </Button>
              </div>
            </div>
          )}
          {cloud?.connected && (
            <TooltipProvider>
              <div className="settings-files">
                {(cloud.files ?? []).length === 0 ? (
                  <div className="ui-empty">暂无云端备份</div>
                ) : (cloud.files ?? []).map((file) => (
                  <div className="settings-file" key={file.id}>
                    <div className="settings-file-main">
                      <span className="settings-file-name mono">{file.name}</span>
                      <span className="settings-row-meta">{formatBackupSize(file.size)} · {formatDateTime(file.lastModifiedDateTime)}</span>
                    </div>
                    <div className="ui-row-actions">
                      <Button
                        type="button"
                        variant="ghost"
                        size="sm"
                        className="h-7 px-2 text-xs text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                        loading={cloudRestoringId === file.id}
                        disabled={restoring || (cloudRestoringId !== null && cloudRestoringId !== file.id)}
                        onClick={() => doCloudRestore(file.id, file.name)}
                      >
                        恢复
                      </Button>
                      <Tooltip>
                        <TooltipTrigger asChild>
                          <Button
                            type="button"
                            variant="ghost"
                            size="icon-sm"
                            className="size-7 text-[var(--console-muted)] hover:text-[var(--console-ink)]"
                            aria-label={`下载 ${file.name}`}
                            onClick={() => void doCloudDownload(file.id, file.name)}
                          >
                            <Download className="size-3.5" />
                          </Button>
                        </TooltipTrigger>
                        <TooltipContent>下载</TooltipContent>
                      </Tooltip>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-sm"
                        className="size-7 text-[var(--console-muted)] hover:text-[var(--console-error)]"
                        aria-label={`删除 ${file.name}`}
                        onClick={() => requestCloudDelete(file.id)}
                      >
                        <Trash2 className="size-3.5" />
                      </Button>
                    </div>
                  </div>
                ))}
              </div>
            </TooltipProvider>
          )}
        </div>

        {cloudError && (
          <Alert className="settings-alert" variant="destructive" showIcon>
            {cloudError}
          </Alert>
        )}
      </RequestState>
    </div>
  )

  const restoreDisabled = restoring || cloudRestoringId !== null

  const localBackupView = (
    <div className="ui-card settings-card settings-restore">
      <div className="settings-row settings-local-head">
        <div className="settings-row-main">
          <b>本地备份</b>
        </div>
        <div className="settings-actions">
          <Button
            type="button"
            variant="outline"
            className="h-[34px] gap-1.5 px-3 text-[13px]"
            loading={backing}
            onClick={doBackup}
          >
            <Download className="size-3.5" />
            下载
          </Button>
        </div>
      </div>
      <div className="p-5 pb-4 max-md:p-4 max-md:pb-3 space-y-3">
        <label
          htmlFor={restoreInputId}
          aria-disabled={restoreDisabled}
          onDragEnter={(event) => {
            event.preventDefault()
            if (!restoreDisabled) setRestoreDragging(true)
          }}
          onDragOver={(event) => {
            event.preventDefault()
            if (!restoreDisabled && !restoreDragging) setRestoreDragging(true)
          }}
          onDragLeave={(event) => {
            if (!event.currentTarget.contains(event.relatedTarget as Node | null)) {
              setRestoreDragging(false)
            }
          }}
          onDrop={(event) => {
            event.preventDefault()
            setRestoreDragging(false)
            selectRestoreFiles(event.dataTransfer.files)
          }}
          className={cn(
            'flex flex-col items-center justify-center gap-1.5 rounded-[var(--app-radius)] border border-dashed px-4 py-5 text-center transition-colors',
            'border-[var(--console-border-strong)] bg-[var(--console-surface)]',
            restoreDisabled
              ? 'cursor-not-allowed opacity-60'
              : 'cursor-pointer hover:border-[var(--console-ink)] focus-within:border-[var(--console-ink)] focus-within:ring-2 focus-within:ring-[var(--console-focus)]',
            restoreDragging && !restoreDisabled && 'border-[var(--console-ink)] bg-[var(--console-hover)]',
          )}
        >
          <UploadCloud className="size-7 text-[var(--console-faint)]" aria-hidden="true" />
          <span className="text-sm font-medium text-[var(--console-ink)]">点击或拖拽备份文件</span>
          <span className="mono text-xs text-[var(--console-faint)]">.tar.gz</span>
          <input
            id={restoreInputId}
            type="file"
            accept=".gz,.tar.gz"
            multiple={false}
            disabled={restoreDisabled}
            className="sr-only"
            aria-label="选择备份文件"
            onChange={(event) => {
              selectRestoreFiles(event.target.files)
              event.target.value = ''
            }}
          />
        </label>
        {restoreFile && (
          <div className="flex items-center justify-between gap-3 rounded-[var(--app-radius)] border border-[var(--console-border)] bg-[var(--console-container)] px-3 py-2 text-sm">
            <div className="flex min-w-0 items-center gap-2.5">
              <FileArchive className="size-4 shrink-0 text-[var(--console-muted)]" aria-hidden="true" />
              <span className="mono truncate text-[var(--console-ink)]">{restoreFile.name}</span>
              <span className="shrink-0 text-xs text-[var(--console-faint)]">{formatBackupSize(restoreFile.size)}</span>
            </div>
            <Button
              type="button"
              variant="ghost"
              size="icon-xs"
              aria-label="移除文件"
              disabled={restoreDisabled}
              onClick={() => setRestoreFile(null)}
            >
              <X className="size-3.5" />
            </Button>
          </div>
        )}
      </div>
      <div className="settings-card-foot">
        <span className="settings-note">将覆盖全部数据并重启面板</span>
        <div className="settings-actions">
          <Button
            type="button"
            variant="destructive"
            size="sm"
            disabled={!restoreFile || restoreDisabled}
            onClick={doRestore}
          >
            {restoring ? '正在恢复…' : '恢复并重启'}
          </Button>
        </div>
      </div>
    </div>
  )

  return (
    <div className="settings-page">
      <PageHeader title="设置" />
      <Pills label="设置分类" items={VIEWS} active={view} onChange={(key) => setView(key as SettingsView)} />
      <div className="settings-view">
        {view === 'general' ? (
          <div className="settings-general-stack">
            {versionView}
            <MonitorSettingsPanel />
            <NotificationSettingsPanel />
          </div>
        ) : view === 'backup' ? (
          <div className="settings-general-stack">
            {localBackupView}
            {cloudBackupView}
          </div>
        ) : <PanelLogsPanel />}
      </div>

      <AlertDialog open={!!confirmState} onOpenChange={(open) => { if (!open && !confirmBusy) setConfirmState(null) }}>
        <AlertDialogContent className="rounded-[var(--app-radius)] border-[var(--console-border)] bg-[var(--console-container)] sm:max-w-[420px]">
          <AlertDialogHeader>
            <AlertDialogTitle className="text-[15px] font-semibold">
              {confirmState?.title}
            </AlertDialogTitle>
            <AlertDialogDescription>
              {confirmState?.description}
            </AlertDialogDescription>
          </AlertDialogHeader>
          <AlertDialogFooter>
            <AlertDialogCancel className="h-[34px] px-3.5 text-[13px]" disabled={confirmBusy}>
              取消
            </AlertDialogCancel>
            <AlertDialogAction
              variant={confirmState?.danger ? 'destructive' : 'default'}
              className="h-[34px] px-3.5 text-[13px]"
              disabled={confirmBusy}
              onClick={(e) => {
                e.preventDefault()
                void runConfirm()
              }}
            >
              {confirmState?.okText}
            </AlertDialogAction>
          </AlertDialogFooter>
        </AlertDialogContent>
      </AlertDialog>
    </div>
  )
}
