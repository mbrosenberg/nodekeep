import { type ReactNode, useEffect, useId, useRef, useState } from 'react'
import { Icon } from './icons'

/** Buttons that a phone shows behind one of its own, below the row around it. A wide screen has space for all of them. */
export function More({ label, children }: { label: string; children: ReactNode }) {
  const [open, setOpen] = useState(false)
  const list = useId()
  const box = useRef<HTMLDivElement>(null)
  const button = useRef<HTMLButtonElement>(null)
  useEffect(() => {
    if (!open) return
    const leave = ({ target }: Event) => {
      if (!box.current?.contains(target as Node)) setOpen(false)
    }
    const press = ({ key }: KeyboardEvent) => {
      if (key !== 'Escape') return
      setOpen(false)
      button.current?.focus()
    }
    const listening = new AbortController()
    document.addEventListener('pointerdown', leave, listening)
    document.addEventListener('focusin', leave, listening)
    document.addEventListener('keydown', press, listening)
    return () => listening.abort()
  }, [open])
  return (
    // Without anything to show, the button is not there either.
    <div ref={box} className="contents has-[>:last-child:empty]:hidden">
      <button
        ref={button}
        type="button"
        aria-label={label}
        title="More"
        aria-expanded={open}
        aria-controls={list}
        onClick={() => setOpen(!open)}
        className="text-bone-2 hover:bg-ground-3 ml-auto inline-flex size-10 items-center justify-center rounded-md md:hidden"
      >
        <Icon name="more" />
      </button>
      <div id={list} className={`md:contents ${open ? '' : 'max-md:hidden'} max-md:raised max-md:absolute max-md:top-full max-md:right-0 max-md:z-20 max-md:mt-2 max-md:flex max-md:min-w-48 max-md:flex-col max-md:p-1 max-md:[&>*]:justify-start max-md:[&>*]:border-transparent`}>
        {children}
      </div>
    </div>
  )
}
