import { type RefObject, useLayoutEffect, useState } from 'react'

/** How wide something is, for what CSS alone cannot decide. It is undefined before the first look. */
export function useWidth(element: RefObject<HTMLElement | null>) {
  const [width, setWidth] = useState<number>()
  useLayoutEffect(() => {
    const box = element.current
    if (!box || typeof ResizeObserver === 'undefined') return
    const look = () => setWidth(box.clientWidth)
    const observer = new ResizeObserver(look)
    look()
    observer.observe(box)
    return () => observer.disconnect()
  }, [element])
  return width
}
