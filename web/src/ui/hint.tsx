import { type ReactNode, useId, useState } from 'react'

/** A word that says what it means to whoever points at it, or reaches it with the keyboard. */
export function Hint({ text, children }: { text: ReactNode; children: ReactNode }) {
  const [open, setOpen] = useState(false)
  const id = useId()
  return (
    <span className="relative inline-block" onPointerEnter={() => setOpen(true)} onPointerLeave={() => setOpen(false)}>
      <button
        type="button"
        aria-describedby={id}
        onFocus={() => setOpen(true)}
        onBlur={() => setOpen(false)}
        onClick={() => setOpen(true)}
        onKeyDown={(event) => {
          if (event.key !== 'Escape' || !open) return
          event.preventDefault()
          setOpen(false)
        }}
        className="hover:text-bone-1 decoration-edge cursor-help underline decoration-dotted underline-offset-4"
      >
        {children}
      </button>
      <span id={id} role="tooltip" className={`raised type-small text-bone-2 absolute top-full left-0 z-20 mt-2.5 w-max max-w-sm p-3 text-left ${open ? 'block' : 'hidden'}`}>
        {text}
      </span>
    </span>
  )
}
