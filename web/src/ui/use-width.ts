import { type RefCallback, useCallback, useState } from 'react'

/**
 * How wide something is, for what CSS alone cannot decide. It is undefined before the first look, which
 * comes before the browser shows anything, and as wide as it can be where nobody can look.
 */
export function useWidth(): [RefCallback<HTMLElement>, number | undefined] {
  const [width, setWidth] = useState(() => (typeof ResizeObserver === 'undefined' ? Infinity : undefined))
  // An element can go and come back, such as the table of a list that was empty for a while.
  const watch = useCallback((box: HTMLElement | null) => {
    if (!box || typeof ResizeObserver === 'undefined') return
    const look = () => setWidth(box.getBoundingClientRect().width)
    const observer = new ResizeObserver(look)
    look()
    observer.observe(box)
    return () => observer.disconnect()
  }, [])
  return [watch, width]
}
