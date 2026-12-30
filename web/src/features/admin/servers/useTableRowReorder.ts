import { useCallback, useRef, useState, type DragEvent as ReactDragEvent, type KeyboardEvent as ReactKeyboardEvent, type MutableRefObject, type PointerEvent as ReactPointerEvent } from 'react'

export interface UseTableRowReorderOptions<T extends { id: number }, R = unknown> {
  sid: number
  currentSIDRef: MutableRefObject<number>
  onApply: (next: T[]) => void
  onSave: (sid: number, order: number[]) => Promise<R>
  onSaved?: (sid: number, result: R, isFinal: boolean) => void
  onError: (error: unknown) => void
  onAnnounce: (message: string) => void
  getLabel: (item: T, index: number) => string
  transform?: (items: T[]) => T[]
}

export function useTableRowReorder<T extends { id: number }, R = unknown>(options: UseTableRowReorderOptions<T, R>) {
  const { sid, currentSIDRef } = options
  const optionsRef = useRef(options)
  optionsRef.current = options

  const itemsRef = useRef<T[]>([])
  const generationRef = useRef(0)
  const pendingRef = useRef<{ sid: number; order: number[] } | null>(null)
  const runningRef = useRef(false)
  const runnerRef = useRef(0)
  const draggedIndexRef = useRef<number | null>(null)
  const [draggedIndex, setDraggedIndexState] = useState<number | null>(null)
  const pointerDragRef = useRef<{ pointerId: number; sourceIndex: number } | null>(null)
  const dropIndexRef = useRef<number | null>(null)
  const [dropIndex, setDropIndexState] = useState<number | null>(null)

  const setDraggedIndex = useCallback((next: number | null) => {
    draggedIndexRef.current = next
    setDraggedIndexState(next)
  }, [])

  const setDropIndex = useCallback((next: number | null) => {
    dropIndexRef.current = next
    setDropIndexState(next)
  }, [])

  const sync = useCallback((items: T[]) => {
    itemsRef.current = items
  }, [])

  const generation = useCallback(() => generationRef.current, [])

  const reset = useCallback(() => {
    itemsRef.current = []
    pendingRef.current = null
    runnerRef.current += 1
    runningRef.current = false
    pointerDragRef.current = null
    setDraggedIndex(null)
    setDropIndex(null)
  }, [setDraggedIndex, setDropIndex])

  const flush = useCallback(async () => {
    if (runningRef.current) return
    runningRef.current = true
    const runner = ++runnerRef.current
    try {
      while (runner === runnerRef.current && pendingRef.current) {
        const pending = pendingRef.current
        pendingRef.current = null
        if (currentSIDRef.current !== pending.sid) continue
        const result = await optionsRef.current.onSave(pending.sid, pending.order)
        if (currentSIDRef.current !== pending.sid) continue
        optionsRef.current.onSaved?.(pending.sid, result, !pendingRef.current)
      }
    } catch (error) {
      if (runner !== runnerRef.current) return
      pendingRef.current = null
      if (currentSIDRef.current === sid) optionsRef.current.onError(error)
    } finally {
      if (runner !== runnerRef.current) return
      runningRef.current = false
      if (pendingRef.current) void flush()
    }
  }, [currentSIDRef, sid])

  const commitMove = useCallback((from: number, to: number) => {
    const current = itemsRef.current
    if (from < 0 || to < 0 || from >= current.length || to >= current.length || from === to) return
    const reordered = [...current]
    const [moved] = reordered.splice(from, 1)
    reordered.splice(to, 0, moved)
    const next = optionsRef.current.transform ? optionsRef.current.transform(reordered) : reordered
    itemsRef.current = next
    generationRef.current += 1
    optionsRef.current.onApply(next)
    optionsRef.current.onAnnounce(`${optionsRef.current.getLabel(moved, from)} 已移动到第 ${to + 1} 位`)
    pendingRef.current = { sid, order: next.map((item) => item.id) }
    void flush()
  }, [flush, sid])

  const handleDrop = useCallback((targetIndex: number) => {
    const sourceIndex = draggedIndexRef.current
    setDraggedIndex(null)
    setDropIndex(null)
    if (sourceIndex === null) return
    commitMove(sourceIndex, targetIndex)
  }, [commitMove, setDraggedIndex, setDropIndex])

  const startPointerDrag = useCallback((event: ReactPointerEvent<HTMLButtonElement>, sourceIndex: number) => {
    if (event.pointerType !== 'touch' && event.pointerType !== 'pen') return
    event.preventDefault()
    event.stopPropagation()
    event.currentTarget.setPointerCapture?.(event.pointerId)
    pointerDragRef.current = { pointerId: event.pointerId, sourceIndex }
    setDraggedIndex(sourceIndex)
    setDropIndex(sourceIndex)
  }, [setDraggedIndex, setDropIndex])

  const movePointerDrag = useCallback((event: ReactPointerEvent<HTMLButtonElement>) => {
    const drag = pointerDragRef.current
    if (!drag || drag.pointerId !== event.pointerId) return
    event.preventDefault()
    const edgeMargin = 48
    if (event.clientY < edgeMargin) window.scrollBy?.(0, -16)
    else if (window.innerHeight - event.clientY < edgeMargin) window.scrollBy?.(0, 16)
    const row = document.elementFromPoint(event.clientX, event.clientY)?.closest('[data-row-key]')
    const rowID = Number(row?.getAttribute('data-row-key'))
    const targetIndex = itemsRef.current.findIndex((item) => item.id === rowID)
    if (targetIndex >= 0) setDropIndex(targetIndex)
  }, [setDropIndex])

  const finishPointerDrag = useCallback((event: ReactPointerEvent<HTMLButtonElement>) => {
    const drag = pointerDragRef.current
    if (!drag || drag.pointerId !== event.pointerId) return
    event.preventDefault()
    if (event.currentTarget.hasPointerCapture?.(event.pointerId)) event.currentTarget.releasePointerCapture?.(event.pointerId)
    pointerDragRef.current = null
    const targetIndex = dropIndexRef.current
    setDraggedIndex(null)
    setDropIndex(null)
    commitMove(drag.sourceIndex, targetIndex ?? drag.sourceIndex)
  }, [commitMove, setDraggedIndex, setDropIndex])

  const cancelPointerDrag = useCallback((event: ReactPointerEvent<HTMLButtonElement>) => {
    const drag = pointerDragRef.current
    if (!drag || drag.pointerId !== event.pointerId) return
    if (event.currentTarget.hasPointerCapture?.(event.pointerId)) event.currentTarget.releasePointerCapture?.(event.pointerId)
    pointerDragRef.current = null
    setDraggedIndex(null)
    setDropIndex(null)
  }, [setDraggedIndex, setDropIndex])

  const rowClassName = useCallback((index: number, base = '') => {
    const classes: string[] = base ? [base] : []
    if (draggedIndex === index) classes.push('is-dragging')
    if (draggedIndex !== null && dropIndex === index && draggedIndex !== index) {
      classes.push(draggedIndex < index ? 'is-drop-after' : 'is-drop-before')
    }
    return classes.join(' ')
  }, [draggedIndex, dropIndex])

  const onRow = useCallback((index: number) => ({
    onDragOver: (event: ReactDragEvent<HTMLElement>) => {
      event.preventDefault()
      if (draggedIndexRef.current !== null && dropIndexRef.current !== index) setDropIndex(index)
    },
    onDrop: () => handleDrop(index),
  }), [handleDrop, setDropIndex])

  const dragHandleProps = useCallback((index: number, ariaLabel: string, describedBy?: string) => ({
    type: 'button' as const,
    draggable: true,
    className: 'rule-drag-handle sd-drag',
    'aria-label': ariaLabel,
    'aria-describedby': describedBy,
    onDragStart: (event: ReactDragEvent<HTMLButtonElement>) => {
      setDraggedIndex(index)
      event.dataTransfer.effectAllowed = 'move'
      event.dataTransfer.setData('text/plain', String(index))
      const row = event.currentTarget.closest('[data-row-key], tr')
      if (row && typeof event.dataTransfer.setDragImage === 'function') event.dataTransfer.setDragImage(row, 24, 24)
    },
    onDragEnd: () => {
      setDraggedIndex(null)
      setDropIndex(null)
    },
    onKeyDown: (event: ReactKeyboardEvent<HTMLButtonElement>) => {
      if (event.key === 'ArrowUp' || event.key === 'ArrowDown') {
        event.preventDefault()
        commitMove(index, index + (event.key === 'ArrowUp' ? -1 : 1))
      }
    },
    onPointerDown: (event: ReactPointerEvent<HTMLButtonElement>) => startPointerDrag(event, index),
    onPointerMove: movePointerDrag,
    onPointerUp: finishPointerDrag,
    onPointerCancel: cancelPointerDrag,
  }), [cancelPointerDrag, commitMove, finishPointerDrag, movePointerDrag, setDraggedIndex, setDropIndex, startPointerDrag])

  return {
    sync,
    generation,
    reset,
    rowClassName,
    onRow,
    dragHandleProps,
  }
}
