import type { ReactNode } from 'react'
import { Loader2, RotateCw } from 'lucide-react'
import { Alert } from './ui/alert'
import { Button } from './ui/button'
import '../styles/settings-user.css'

function Message({ title, detail }: { title: string; detail?: ReactNode }) {
  return <span className="request-state-msg"><b>{title}</b>{detail ? <span>{detail}</span> : null}</span>
}

export function RequestState({
  loading,
  error,
  hasData,
  empty = false,
  emptyDescription = '暂无数据',
  onRetry,
  children,
}: {
  loading: boolean
  error?: string | null
  hasData: boolean
  empty?: boolean
  emptyDescription?: ReactNode
  onRetry?: () => void
  children: ReactNode
}) {
  if (loading && !hasData) {
    return (
      <div className="request-state request-state-loading" role="status" aria-label="加载中">
        <Loader2 className="size-4 animate-spin text-[var(--console-muted)]" />
      </div>
    )
  }

  const retry = onRetry ? (
    <Button size="sm" variant="ghost" className="h-7 gap-1 px-2 text-xs" onClick={onRetry} aria-label="重试">
      <RotateCw className="size-3.5" />
      重试
    </Button>
  ) : undefined

  if (error && !hasData) {
    return (
      <div className="request-state">
        <Alert className="request-state-alert" variant="destructive" action={retry}>
          <Message title="加载失败" detail={error} />
        </Alert>
      </div>
    )
  }

  return (
    <>
      {error ? (
        <Alert className="request-state-alert request-state-stale" variant="warning" action={retry}>
          <Message title="刷新失败" detail={error} />
        </Alert>
      ) : loading ? (
        <div className="request-state-refreshing" role="status" aria-live="polite" aria-label="正在刷新">
          <i />
        </div>
      ) : null}
      {empty ? <div className="request-state-empty ui-empty">{emptyDescription}</div> : children}
    </>
  )
}
