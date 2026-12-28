import { forwardRef } from 'react'
import { Input } from './ui/input'
import { SimpleSelect } from './ui/simple-select'
import {
  UPDATE_INTERVAL_UNIT_MINUTES,
  UPDATE_INTERVAL_UNIT_OPTIONS,
  type UpdateIntervalUnit,
  type UpdateIntervalValue,
} from '../lib/updateInterval'

export interface UpdateIntervalInputProps {
  id?: string
  value?: UpdateIntervalValue
  onChange?: (next: UpdateIntervalValue) => void
  onBlur?: () => void
  disabled?: boolean
  maxMinutes?: number
}

export const UpdateIntervalInput = forwardRef<HTMLInputElement, UpdateIntervalInputProps>(
  function UpdateIntervalInput(
    { id, value, onChange, onBlur, disabled, maxMinutes = 43200 },
    ref,
  ) {
    const current: UpdateIntervalValue = value ?? { amount: 1, unit: 'h' }
    const maxForUnit = Math.max(1, Math.floor(maxMinutes / UPDATE_INTERVAL_UNIT_MINUTES[current.unit]))

    return (
      <div className="ui-interval-input">
        <Input
          ref={ref}
          id={id}
          type="number"
          min={1}
          max={maxForUnit}
          step={1}
          disabled={disabled}
          className="mono h-[34px]"
          value={current.amount ?? ''}
          onBlur={onBlur}
          onChange={(e) => {
            const raw = e.target.value.trim()
            if (!raw) {
              onChange?.({ ...current, amount: null })
              return
            }
            const parsed = Number.parseInt(raw, 10)
            onChange?.({ ...current, amount: Number.isNaN(parsed) ? null : parsed })
          }}
        />
        <SimpleSelect
          aria-label="更新间隔单位"
          disabled={disabled}
          value={current.unit}
          options={UPDATE_INTERVAL_UNIT_OPTIONS}
          onValueChange={(unit) => onChange?.({ ...current, unit: unit as UpdateIntervalUnit })}
        />
      </div>
    )
  },
)
