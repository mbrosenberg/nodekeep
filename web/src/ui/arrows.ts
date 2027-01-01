import type { KeyboardEvent } from 'react'

/**
 * Lets the arrows go from one of some tabs or choices to the next, and opens it at once. All of them are
 * one stop of the keyboard, so only the open one has a place in the order of the page.
 */
export function pressArrow(event: KeyboardEvent<HTMLElement>) {
  const step = { ArrowLeft: -1, ArrowRight: 1 }[event.key]
  if (!step || event.altKey || event.ctrlKey || event.metaKey) return
  const all = [...event.currentTarget.querySelectorAll<HTMLElement>('a, button')]
  const at = all.indexOf(event.target as HTMLElement)
  const next = all.at((at + step) % all.length)
  if (at < 0 || !next) return
  event.preventDefault()
  next.focus()
  next.click()
}
