import type { ReactNode } from 'react'
import { ToggleGroup as ToggleGroupPrimitive } from 'radix-ui'
import { cn } from '@/lib/util'

export interface SegmentedOption<T extends string | number = string> {
  label: ReactNode
  value: T
  disabled?: boolean
}

export function Segmented<T extends string | number = string>({
  options,
  value,
  onChange,
  block,
  className,
  id,
  'aria-label': ariaLabel,
}: {
  options: (T | SegmentedOption<T>)[]
  value?: T
  onChange?: (value: T) => void
  block?: boolean
  className?: string
  id?: string
  'aria-label'?: string
}) {
  const items = options.map((o) => (typeof o === 'object' ? o : { label: o, value: o }))
  return (
    <ToggleGroupPrimitive.Root
      id={id}
      aria-label={ariaLabel}
      type="single"
      value={value === undefined ? '' : String(value)}
      onValueChange={(v) => {
        const item = items.find((o) => String(o.value) === v)
        if (item) onChange?.(item.value)
      }}
      className={cn('ui-segmented', block ? 'ui-segmented-block' : 'w-fit', className)}
    >
      {items.map((option) => (
        <ToggleGroupPrimitive.Item
          key={String(option.value)}
          value={String(option.value)}
          disabled={option.disabled}
          className={cn('ui-segmented-item', option.value === value && 'ui-segmented-item-selected')}
        >
          <span className="ui-segmented-item-label">{option.label}</span>
        </ToggleGroupPrimitive.Item>
      ))}
    </ToggleGroupPrimitive.Root>
  )
}
