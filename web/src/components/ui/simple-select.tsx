import type { ReactNode } from 'react'
import { cn } from '@/lib/util'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from './select'

export interface SimpleSelectOption {
  value: string
  label: ReactNode
  disabled?: boolean
}

export function SimpleSelect({
  options,
  value,
  onValueChange,
  placeholder,
  disabled,
  size = 'default',
  className,
  id,
  'aria-label': ariaLabel,
}: {
  options: SimpleSelectOption[]
  value?: string
  onValueChange?: (value: string) => void
  placeholder?: string
  disabled?: boolean
  size?: 'sm' | 'default'
  className?: string
  id?: string
  'aria-label'?: string
}) {
  return (
    <Select value={value || undefined} onValueChange={onValueChange} disabled={disabled}>
      <SelectTrigger id={id} size={size} aria-label={ariaLabel} className={cn('w-full', className)}>
        <SelectValue placeholder={placeholder} />
      </SelectTrigger>
      <SelectContent position="popper">
        {options.map((opt) => (
          <SelectItem key={opt.value} value={opt.value} disabled={opt.disabled}>
            {opt.label}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  )
}
