import { useEffect, useId, useRef, useState } from 'react'
import { Check, X } from 'lucide-react'
import { Field, FieldLabel } from '@/components/ui/field'
import { Input } from './ui/input'
import { Popover, PopoverContent, PopoverTrigger } from './ui/popover'
import { SimpleSelect } from './ui/simple-select'
import { Switch } from './ui/switch'
import { Textarea } from './ui/textarea'
import type { JSONSchema } from '../lib/singboxSchema'
import { JsonCodeEditor } from './JsonCodeEditor'

function sortSchemaEntries(entries: [string, JSONSchema][]) {
  return [...entries].sort(([, a], [, b]) => {
    const ao = a['x-ui']?.order ?? 999
    const bo = b['x-ui']?.order ?? 999
    return ao - bo
  })
}

function splitLines(text: string): string[] {
  return text
    .split(/[\n,]/)
    .map((item) => item.trim())
    .filter(Boolean)
}

function joinLines(arr: unknown): string {
  return Array.isArray(arr) ? arr.map(String).join('\n') : ''
}

function SchemaJsonObjectField({
  fieldId,
  label,
  current,
  onUpdate,
  onErrorChange,
}: {
  fieldId: string
  label: string
  current: unknown
  onUpdate: (nextVal: unknown) => void
  onErrorChange?: (error: string | null) => void
}) {
  const externalText =
    current && typeof current === 'object' ? JSON.stringify(current, null, 2) : ''
  const [draft, setDraft] = useState(externalText)
  const [jsonError, setJsonError] = useState<string | null>(null)
  const onErrorChangeRef = useRef(onErrorChange)
  onErrorChangeRef.current = onErrorChange

  const reportError = (next: string | null) => {
    setJsonError(next)
    onErrorChangeRef.current?.(next)
  }

  useEffect(() => () => {
    onErrorChangeRef.current?.(null)
  }, [])

  useEffect(() => {
    const trimmed = draft.trim()
    if (!trimmed) {
      reportError(null)
      if (externalText) setDraft(externalText)
      return
    }
    try {
      const parsed = JSON.parse(trimmed)
      reportError(null)
      if (JSON.stringify(parsed, null, 2) !== externalText) {
        setDraft(externalText)
      }
    } catch {
      // Preserve in-progress user draft while JSON is incomplete
    }
  }, [externalText])

  return (
    <Field className="fm-full">
      <FieldLabel htmlFor={fieldId}>{label}</FieldLabel>
      <JsonCodeEditor
        ariaLabel={label}
        value={draft}
        onChange={(raw) => {
          setDraft(raw)
          const trimmed = raw.trim()
          if (!trimmed) {
            reportError(null)
            onUpdate(undefined)
            return
          }
          try {
            const parsed = JSON.parse(trimmed)
            if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
              reportError(null)
              onUpdate(parsed)
            } else {
              reportError('请输入有效的 JSON 对象（{ ... }）')
            }
          } catch {
            reportError('JSON 语法格式有误，修改尚未生效')
          }
        }}
      />
      {jsonError ? <div className="mt-1 text-[12px] text-[var(--console-error)]">{jsonError}</div> : null}
    </Field>
  )
}

function SchemaLinesArrayField({
  fieldId,
  label,
  placeholder,
  fullWidth,
  isIntArray,
  current,
  onUpdate,
  onErrorChange,
}: {
  fieldId: string
  label: string
  placeholder?: string
  fullWidth?: boolean
  isIntArray: boolean
  current: unknown
  onUpdate: (nextVal: unknown) => void
  onErrorChange?: (error: string | null) => void
}) {
  const externalText = joinLines(current)
  const [draft, setDraft] = useState(externalText)
  const [focused, setFocused] = useState(false)
  const [inputError, setInputError] = useState('')
  const onErrorChangeRef = useRef(onErrorChange)
  onErrorChangeRef.current = onErrorChange

  useEffect(() => () => {
    onErrorChangeRef.current?.(null)
  }, [])

  useEffect(() => {
    if (!focused && !inputError) {
      setDraft(externalText)
    }
  }, [externalText, focused, inputError])

  return (
    <Field className={fullWidth ? 'fm-full' : undefined}>
      <FieldLabel htmlFor={fieldId}>{label}</FieldLabel>
      <Textarea
        id={fieldId}
        rows={Math.min(4, Math.max(1, draft.split('\n').length))}
        className="mono min-h-[34px]"
        placeholder={placeholder}
        value={draft}
        onFocus={() => setFocused(true)}
        onBlur={() => {
          setFocused(false)
          if (!inputError) setDraft(externalText)
        }}
        onChange={(e) => {
          const raw = e.target.value
          setDraft(raw)
          const items = splitLines(raw)
          if (isIntArray) {
            const invalid = items.some((item) => !/^-?\d+$/.test(item) || !Number.isSafeInteger(Number(item)))
            if (invalid) {
              const err = '请输入整数，每行或逗号分隔'
              setInputError(err)
              onErrorChangeRef.current?.(err)
              return
            }
            setInputError('')
            onErrorChangeRef.current?.(null)
            onUpdate(items.map(Number))
          } else {
            setInputError('')
            onErrorChangeRef.current?.(null)
            onUpdate(items)
          }
        }}
      />
      {inputError ? <div className="mt-1 text-[12px] text-[var(--console-error)]">{inputError}</div> : null}
    </Field>
  )
}

function SchemaTagsField({
  fieldId,
  label,
  placeholder,
  fullWidth,
  isIntArray,
  current,
  enumOptions,
  onUpdate,
  onErrorChange,
}: {
  fieldId: string
  label: string
  placeholder?: string
  fullWidth?: boolean
  isIntArray: boolean
  current: unknown
  enumOptions: string[]
  onUpdate: (nextVal: unknown) => void
  onErrorChange?: (error: string | null) => void
}) {
  const [draft, setDraft] = useState('')
  const [open, setOpen] = useState(false)
  const [tagError, setTagError] = useState<string | null>(null)
  const onErrorChangeRef = useRef(onErrorChange)
  onErrorChangeRef.current = onErrorChange
  const values = Array.isArray(current) ? current.map(String) : []

  useEffect(() => () => {
    onErrorChangeRef.current?.(null)
  }, [])

  const reportError = (next: string | null) => {
    setTagError(next)
    onErrorChangeRef.current?.(next)
  }

  const commit = (nextVals: string[]) => {
    if (isIntArray) {
      const valid = nextVals.every((item) => /^-?\d+$/.test(item.trim()) && Number.isSafeInteger(Number(item)))
      if (!valid) {
        reportError(`${label} 仅支持整数`)
        return
      }
      reportError(null)
      onUpdate(nextVals.map(Number))
    } else {
      reportError(null)
      onUpdate(nextVals)
    }
  }

  const toggleToken = (token: string) => {
    const trimmed = token.trim()
    if (!trimmed) return
    if (values.includes(trimmed)) commit(values.filter((item) => item !== trimmed))
    else commit([...values, trimmed])
  }

  const addToken = (token: string) => {
    const trimmed = token.trim()
    if (!trimmed) return
    if (!values.includes(trimmed)) commit([...values, trimmed])
    setDraft('')
  }

  return (
    <Field className={fullWidth ? 'fm-full' : undefined}>
      <FieldLabel htmlFor={fieldId}>{label}</FieldLabel>
      <Popover open={open && enumOptions.length > 0} onOpenChange={setOpen}>
        <PopoverTrigger asChild>
          <div className="flex min-h-[34px] flex-wrap items-center gap-1.5 rounded-md border border-input bg-transparent px-2.5 py-1 text-sm dark:bg-input/30">
            {values.map((v) => (
              <span key={v} className="ui-tag inline-flex items-center gap-1">
                {v}
                <button
                  type="button"
                  aria-label={`移除 ${v}`}
                  onClick={(e) => { e.stopPropagation(); commit(values.filter((item) => item !== v)) }}
                  className="opacity-70 hover:opacity-100"
                >
                  <X className="size-3" />
                </button>
              </span>
            ))}
            <input
              id={fieldId}
              role="combobox"
              aria-expanded={open && enumOptions.length > 0}
              className="mono min-w-[80px] flex-1 border-0 bg-transparent text-sm outline-none"
              placeholder={values.length === 0 ? placeholder : undefined}
              value={draft}
              onClick={() => { if (enumOptions.length > 0) setOpen(true) }}
              onChange={(e) => { setDraft(e.target.value); if (enumOptions.length > 0) setOpen(true) }}
              onKeyDown={(e) => {
                if (e.key === 'Enter' || e.key === ',') {
                  e.preventDefault()
                  addToken(draft)
                } else if (e.key === 'Backspace' && !draft && values.length > 0) {
                  commit(values.slice(0, -1))
                }
              }}
              onBlur={() => addToken(draft)}
            />
          </div>
        </PopoverTrigger>
        {enumOptions.length > 0 && (
          <PopoverContent align="start" className="w-56 p-1" onOpenAutoFocus={(e) => e.preventDefault()}>
            {enumOptions.map((opt) => {
              const selected = values.includes(opt)
              return (
                <button
                  key={opt}
                  type="button"
                  onMouseDown={(e) => e.preventDefault()}
                  onClick={() => toggleToken(opt)}
                  className="flex w-full items-center justify-between rounded-sm px-2 py-1.5 text-left text-sm hover:bg-accent hover:text-accent-foreground"
                >
                  <span className="mono">{opt}</span>
                  {selected && <Check className="size-3.5 opacity-70" />}
                </button>
              )
            })}
          </PopoverContent>
        )}
      </Popover>
      {tagError ? <div className="mt-1 text-[12px] text-[var(--console-error)]">{tagError}</div> : null}
    </Field>
  )
}

const CLEAR_SENTINEL = '__schema_clear__'

export function SchemaFieldList({
  properties,
  value,
  onChange,
  excludeKeys,
  idPrefix = 'schema',
  onJsonErrorChange,
}: {
  properties: Record<string, JSONSchema>
  value: Record<string, unknown>
  onChange: (next: Record<string, unknown>) => void
  excludeKeys?: Set<string>
  idPrefix?: string
  onJsonErrorChange?: (fieldKey: string, error: string | null) => void
}) {
  const autoId = useId()
  const entries = sortSchemaEntries(
    Object.entries(properties).filter(([key]) => !excludeKeys?.has(key)),
  )

  if (entries.length === 0) return null

  const updateKey = (key: string, nextVal: unknown) => {
    const next = { ...value }
    if (
      nextVal === undefined ||
      nextVal === null ||
      nextVal === '' ||
      (Array.isArray(nextVal) && nextVal.length === 0)
    ) {
      delete next[key]
    } else {
      next[key] = nextVal
    }
    onChange(next)
  }

  const switchEntries = entries.filter(
    ([, schema]) => schema.type === 'boolean' || schema['x-ui']?.widget === 'switch',
  )
  const objectEntries = entries.filter(
    ([, schema]) => schema.type === 'object' && schema.properties && schema['x-ui']?.widget !== 'json',
  )
  const regularEntries = entries.filter(
    ([, schema]) =>
      schema.type !== 'boolean' &&
      schema['x-ui']?.widget !== 'switch' &&
      !(schema.type === 'object' && schema.properties && schema['x-ui']?.widget !== 'json'),
  )

  return (
    <>
      {regularEntries.map(([key, schema]) => {
        const ui = schema['x-ui']
        const label = ui?.label || key
        const fieldId = `${idPrefix}-${autoId}-${key}`
        const current = value[key]

        if (schema.type === 'object' || ui?.widget === 'json') {
          return (
            <SchemaJsonObjectField
              key={key}
              fieldId={fieldId}
              label={label}
              current={current}
              onUpdate={(nextVal) => updateKey(key, nextVal)}
              onErrorChange={onJsonErrorChange ? (err) => onJsonErrorChange(`${idPrefix}.${key}`, err) : undefined}
            />
          )
        }

        if (schema.type === 'array') {
          const isIntArray = schema.items?.type === 'integer' || schema.items?.type === 'number'
          if (ui?.widget === 'tags' || ui?.widget === 'multiselect') {
            return (
              <SchemaTagsField
                key={key}
                fieldId={fieldId}
                label={label}
                placeholder={ui?.placeholder}
                fullWidth={ui?.full_width}
                isIntArray={isIntArray}
                current={current}
                enumOptions={(schema.items?.enum ?? []).filter((opt) => opt !== '').map(String)}
                onUpdate={(nextVal) => updateKey(key, nextVal)}
                onErrorChange={onJsonErrorChange ? (err) => onJsonErrorChange(`${idPrefix}.${key}`, err) : undefined}
              />
            )
          }

          return (
            <SchemaLinesArrayField
              key={key}
              fieldId={fieldId}
              label={label}
              placeholder={ui?.placeholder}
              fullWidth={ui?.full_width}
              isIntArray={isIntArray}
              current={current}
              onUpdate={(nextVal) => updateKey(key, nextVal)}
              onErrorChange={onJsonErrorChange ? (err) => onJsonErrorChange(`${idPrefix}.${key}`, err) : undefined}
            />
          )
        }

        if (schema.enum && schema.enum.length > 0) {
          const isNumEnum = schema.type === 'integer' || schema.type === 'number'
          const emptyLabel = schema.enum.includes('') ? ui?.placeholder : undefined
          const options = [
            ...(emptyLabel ? [{ value: CLEAR_SENTINEL, label: emptyLabel }] : [{ value: CLEAR_SENTINEL, label: ui?.placeholder || '默认' }]),
            ...schema.enum
              .filter((opt) => opt !== '')
              .map((opt) => ({
                value: String(opt),
                label: String(opt),
              })),
          ]
          return (
            <Field key={key} className={ui?.full_width ? 'fm-full' : undefined}>
              <FieldLabel htmlFor={fieldId}>{label}</FieldLabel>
              <SimpleSelect
                id={fieldId}
                placeholder={ui?.placeholder}
                value={current !== undefined && current !== '' ? String(current) : CLEAR_SENTINEL}
                options={options}
                onValueChange={(val) => {
                  if (val === CLEAR_SENTINEL || val === '') updateKey(key, undefined)
                  else updateKey(key, isNumEnum ? Number(val) : val)
                }}
              />
            </Field>
          )
        }

        if (schema.type === 'integer' || schema.type === 'number') {
          return (
            <Field key={key} className={ui?.full_width ? 'fm-full' : undefined}>
              <FieldLabel htmlFor={fieldId}>{label}</FieldLabel>
              <Input
                id={fieldId}
                type="number"
                className="mono h-[34px]"
                min={schema.minimum}
                max={schema.maximum}
                step={schema.type === 'integer' ? 1 : 'any'}
                value={typeof current === 'number' ? current : ''}
                onChange={(e) => {
                  const raw = e.target.value.trim()
                  if (!raw) {
                    updateKey(key, undefined)
                    return
                  }
                  const n = Number(raw)
                  if (!Number.isNaN(n)) updateKey(key, n)
                }}
              />
            </Field>
          )
        }

        if (ui?.widget === 'password') {
          return (
            <Field key={key} className={ui?.full_width ? 'fm-full' : undefined}>
              <FieldLabel htmlFor={fieldId}>{label}</FieldLabel>
              <Input
                id={fieldId}
                type="password"
                className="mono h-[34px]"
                placeholder={ui?.placeholder}
                value={typeof current === 'string' ? current : ''}
                onChange={(e) => updateKey(key, e.target.value)}
              />
            </Field>
          )
        }

        return (
          <Field key={key} className={ui?.full_width ? 'fm-full' : undefined}>
            <FieldLabel htmlFor={fieldId}>{label}</FieldLabel>
            <Input
              id={fieldId}
              className="mono h-[34px]"
              placeholder={ui?.placeholder}
              value={typeof current === 'string' ? current : ''}
              onChange={(e) => updateKey(key, e.target.value)}
            />
          </Field>
        )
      })}

      {switchEntries.length > 0 && (
        <div className="fm-switches">
          {switchEntries.map(([key, schema]) => {
            const ui = schema['x-ui']
            const label = ui?.label || key
            const fieldId = `${idPrefix}-${autoId}-${key}`
            const checked = value[key] !== undefined ? Boolean(value[key]) : Boolean(schema.default)
            return (
              <div key={key} className="ui-form-item fm-switch">
                <div className="ui-form-item-row">
                  <div className="ui-form-item-label">
                    <label htmlFor={fieldId}>{label}</label>
                  </div>
                  <div className="ui-form-item-control">
                    <Switch
                      id={fieldId}
                      checked={checked}
                      onCheckedChange={(nextChecked) => {
                        if (nextChecked) {
                          updateKey(key, true)
                        } else if (schema.default === true) {
                          updateKey(key, false)
                        } else {
                          updateKey(key, undefined)
                        }
                      }}
                    />
                  </div>
                </div>
              </div>
            )
          })}
        </div>
      )}

      {objectEntries.map(([key, schema]) => {
        const ui = schema['x-ui']
        const label = ui?.label || key
        const current = value[key]
        const objVal =
          current && typeof current === 'object' && !Array.isArray(current)
            ? (current as Record<string, unknown>)
            : {}
        return (
          <div key={key} className="fm-full border-t border-[var(--console-border)] pt-3 mt-1">
            <div className="text-[12px] font-medium mb-2 text-[var(--console-muted)]">{label}</div>
            <div className="fm-grid">
              <SchemaFieldList
                properties={schema.properties!}
                value={objVal}
                onChange={(nested) => {
                  if (Object.keys(nested).length === 0) {
                    updateKey(key, undefined)
                  } else {
                    updateKey(key, nested)
                  }
                }}
                idPrefix={`${idPrefix}-${key}`}
                onJsonErrorChange={onJsonErrorChange}
              />
            </div>
          </div>
        )
      })}
    </>
  )
}
