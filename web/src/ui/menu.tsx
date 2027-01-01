import { type KeyboardEvent, type ReactNode, useEffect, useId, useRef, useState } from 'react'
import { IconButton } from './icon-button'
import { MenuContext } from './menu-context'

/** How far a menu stays away from its button, and from the edge of the window. */
const distance = 4

/**
 * What else somebody can do with something, behind a button with three dots. Inside, there are the same
 * buttons and links as elsewhere.
 */
export function Menu({ label, children }: { label: string; children: ReactNode }) {
  const [open, setOpen] = useState(false)
  const id = useId()
  const button = useRef<HTMLButtonElement>(null)
  const list = useRef<HTMLDivElement>(null)

  useEffect(() => {
    const from = button.current
    const box = list.current
    if (!open || !from || !box) return
    box.showPopover()
    // It lies above everything, so it does not move with its button.
    const place = from.getBoundingClientRect()
    const below = place.bottom + distance
    const fits = below + box.offsetHeight + distance <= window.innerHeight
    box.style.top = `${fits ? below : Math.max(distance, place.top - distance - box.offsetHeight)}px`
    box.style.left = `${Math.max(distance, place.right - box.offsetWidth)}px`
    entriesOf(box)[0]?.focus()
    const leave = ({ target }: Event) => {
      if (!box.contains(target as Node) && !from.contains(target as Node)) setOpen(false)
    }
    const close = () => setOpen(false)
    const scroll = ({ target }: Event) => {
      if (!box.contains(target as Node) && Math.abs(from.getBoundingClientRect().top - place.top) > 1) close()
    }
    const listening = new AbortController()
    document.addEventListener('pointerdown', leave, listening)
    document.addEventListener('scroll', scroll, { capture: true, signal: listening.signal })
    window.addEventListener('resize', close, listening)
    return () => {
      listening.abort()
      if (box.isConnected) box.hidePopover()
    }
  }, [open])

  const press = (event: KeyboardEvent) => {
    if (!open) return
    const entries = list.current ? entriesOf(list.current) : []
    const at = entries.indexOf(document.activeElement as HTMLElement)
    const to = { ArrowDown: at + 1, ArrowUp: at - 1, Home: 0, End: -1 }[event.key]
    if (event.key === 'Escape') {
      // What is behind it stays open.
      event.preventDefault()
      button.current?.focus()
      setOpen(false)
    } else if (event.key === 'Tab') setOpen(false)
    else if (to !== undefined) {
      event.preventDefault()
      entries.at(to % entries.length)?.focus()
    }
    event.stopPropagation()
  }

  return (
    <MenuContext value>
      <span className="contents has-[>[role=menu]:empty]:hidden" onKeyDown={press}>
        <IconButton
          ref={button}
          icon="more"
          title="More"
          aria-label={`More for ${label}`}
          aria-haspopup="menu"
          aria-expanded={open}
          aria-controls={id}
          onClick={() => setOpen(!open)}
        />
        <div
          ref={list}
          id={id}
          role="menu"
          aria-label={`More for ${label}`}
          popover="manual"
          onClick={() => {
            button.current?.focus()
            setOpen(false)
          }}
          className="raised text-bone-1 fixed inset-auto m-0 max-w-60 min-w-42 flex-col p-1 open:flex"
        >
          {children}
        </div>
      </span>
    </MenuContext>
  )
}

const entriesOf = (box: HTMLElement) => [...box.querySelectorAll<HTMLElement>('[role=menuitem]:not(:disabled)')]
