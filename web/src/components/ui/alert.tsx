import * as React from 'react'
import { cva, type VariantProps } from 'class-variance-authority'
import { AlertCircle, AlertTriangle, CheckCircle2, Info } from 'lucide-react'
import { cn } from '@/lib/util'

const alertVariants = cva(
  'relative flex w-full items-start gap-2.5 rounded-lg border px-3.5 py-2.5 text-[13px] leading-relaxed',
  {
    variants: {
      variant: {
        default: 'border-[var(--console-border)] bg-[var(--console-surface)] text-[var(--console-ink)]',
        info: 'border-[var(--console-border)] bg-[var(--console-surface)] text-[var(--console-ink)]',
        success: 'border-[var(--console-success)]/30 bg-[var(--console-success)]/8 text-[var(--console-ink)]',
        warning: 'border-[var(--console-warning)]/35 bg-[var(--console-warning)]/8 text-[var(--console-ink)]',
        destructive: 'border-[var(--console-error)]/35 bg-[var(--console-error)]/8 text-[var(--console-ink)]',
      },
    },
    defaultVariants: {
      variant: 'default',
    },
  },
)

const ICONS = {
  default: Info,
  info: Info,
  success: CheckCircle2,
  warning: AlertTriangle,
  destructive: AlertCircle,
} as const

const ICON_COLORS = {
  default: 'text-[var(--console-muted)]',
  info: 'text-[var(--console-link)]',
  success: 'text-[var(--console-success)]',
  warning: 'text-[var(--console-warning)]',
  destructive: 'text-[var(--console-error)]',
} as const

export function Alert({
  className,
  variant = 'default',
  showIcon = true,
  action,
  children,
  ...props
}: React.ComponentProps<'div'> &
  VariantProps<typeof alertVariants> & {
    showIcon?: boolean
    action?: React.ReactNode
  }) {
  const v = variant ?? 'default'
  const Icon = ICONS[v]
  return (
    <div role="alert" data-slot="alert" className={cn(alertVariants({ variant: v }), className)} {...props}>
      {showIcon && <Icon className={cn('mt-0.5 size-4 shrink-0', ICON_COLORS[v])} />}
      <div className="min-w-0 flex-1">{children}</div>
      {action && <div className="shrink-0">{action}</div>}
    </div>
  )
}
