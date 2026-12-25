import { useEffect, useState, type RefObject } from 'react'

export interface SvgChartSize {
  width: number
  height: number
}

// Measures the rendered <svg> box so viewBox matches actual CSS dimensions 1:1
// instead of letterboxing when CSS constrains SVG height (e.g. max-height: 208px).
export function useSvgChartSize(
  svgRef: RefObject<SVGSVGElement | null>,
  containerRef: RefObject<HTMLDivElement | null>,
  fallbackHeight: number,
  active = true,
): SvgChartSize {
  const [size, setSize] = useState<SvgChartSize>({ width: 1, height: fallbackHeight })

  useEffect(() => {
    if (!active) return
    const svg = svgRef.current
    const container = containerRef.current
    const target = svg ?? container
    if (!target) return

    const measure = () => {
      const svgRect = svg?.getBoundingClientRect()
      const containerRect = container?.getBoundingClientRect()
      const rawWidth =
        (svgRect?.width || 0) ||
        (containerRect?.width || 0) ||
        svg?.clientWidth ||
        container?.clientWidth ||
        0
      const rawHeight = (svgRect?.height || 0) || svg?.clientHeight || 0
      const nextWidth = Math.max(1, Math.floor(rawWidth))
      const nextHeight = rawHeight > 0 ? Math.max(1, Math.floor(rawHeight)) : fallbackHeight
      setSize((prev) =>
        prev.width === nextWidth && prev.height === nextHeight
          ? prev
          : { width: nextWidth, height: nextHeight },
      )
    }

    measure()
    const observer = new ResizeObserver(measure)
    observer.observe(target)
    if (container && container !== target) {
      observer.observe(container)
    }
    return () => observer.disconnect()
  }, [svgRef, containerRef, fallbackHeight, active])

  return size
}

// Converts pointer clientX into SVG viewBox X coordinates, accounting for
// default preserveAspectRatio="xMidYMid meet" scaling and horizontal centering
// whenever the rendered box aspect ratio differs from the viewBox.
export function clientXToViewBoxX(
  clientX: number,
  rect: Pick<DOMRect, 'left' | 'width' | 'height'>,
  viewBoxWidth: number,
  viewBoxHeight: number,
): number {
  if (rect.width <= 0 || viewBoxWidth <= 0) return 0
  if (rect.height > 0 && viewBoxHeight > 0) {
    const scale = Math.min(rect.width / viewBoxWidth, rect.height / viewBoxHeight)
    if (scale > 0) {
      const renderedWidth = viewBoxWidth * scale
      const offsetX = (rect.width - renderedWidth) / 2
      return (clientX - rect.left - offsetX) / scale
    }
  }
  return ((clientX - rect.left) / rect.width) * viewBoxWidth
}
