import { useRef, type KeyboardEvent } from 'react'
import { Braces, List } from 'lucide-react'

export type EditorMode = 'form' | 'json'

const MODES: readonly { value: EditorMode; label: string }[] = [
  { value: 'form', label: '表单' },
  { value: 'json', label: 'JSON' },
]

export function EditorModeToggle({
  value,
  onChange,
  ariaLabel,
  disabled = false,
}: {
  value: EditorMode
  onChange: (next: EditorMode) => void
  ariaLabel: string
  disabled?: boolean
}) {
  const buttonRefs = useRef<(HTMLButtonElement | null)[]>([])

  const onKeyDown = (event: KeyboardEvent<HTMLButtonElement>, index: number) => {
    if (disabled) return
    if (event.key !== 'ArrowLeft' && event.key !== 'ArrowRight' && event.key !== 'ArrowUp' && event.key !== 'ArrowDown') return
    event.preventDefault()
    const delta = event.key === 'ArrowLeft' || event.key === 'ArrowUp' ? -1 : 1
    const nextIndex = (index + delta + MODES.length) % MODES.length
    const next = MODES[nextIndex].value
    if (next !== value) onChange(next)
    buttonRefs.current[nextIndex]?.focus()
  }

  return (
    <div
      role="radiogroup"
      aria-label={ariaLabel}
      className="fm-mode-toggle"
    >
      {MODES.map((mode, index) => {
        const checked = value === mode.value
        return (
          <button
            key={mode.value}
            ref={(el) => { buttonRefs.current[index] = el }}
            type="button"
            role="radio"
            aria-checked={checked}
            tabIndex={checked ? 0 : -1}
            disabled={disabled}
            onClick={() => onChange(mode.value)}
            onKeyDown={(event) => onKeyDown(event, index)}
            className={`fm-mode-toggle-btn ${checked ? 'is-active' : ''}`}
          >
            {mode.value === 'form'
              ? <List className="size-3.5 shrink-0" aria-hidden="true" />
              : <Braces className="size-3.5 shrink-0" aria-hidden="true" />}
            <span>{mode.label}</span>
          </button>
        )
      })}
    </div>
  )
}
