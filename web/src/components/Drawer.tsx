import { useLayoutEffect, useRef, type ReactNode } from 'react'
import { Icon } from './Icon'

interface Props {
  title: string
  subtitle?: ReactNode
  /** Shown next to the title. */
  status?: ReactNode
  /** Actions that stay visible at the bottom. */
  footer?: ReactNode
  onClose: () => void
  children: ReactNode
}

/** A panel at the side of the page, or a full page on small screens. */
export function Drawer({ title, subtitle, status, footer, onClose, children }: Props) {
  const dialog = useRef<HTMLDialogElement>(null)

  // The browser keeps the focus inside, and returns it when the dialog closes.
  // That works only while the element is in the document.
  useLayoutEffect(() => {
    const element = dialog.current
    element?.showModal()
    return () => element?.close()
  }, [])

  return (
    <dialog
      ref={dialog}
      aria-label={title}
      onCancel={(event) => {
        event.preventDefault()
        onClose()
      }}
      // Only clicks on the backdrop reach the dialog element itself.
      onClick={(event) => event.target === event.currentTarget && onClose()}
      className="fixed inset-y-0 right-0 left-auto m-0 h-dvh max-h-none w-full max-w-none bg-surface-2 text-ink backdrop:bg-canvas/60 lg:w-[540px] lg:border-l lg:border-line-strong"
    >
      <div className="flex h-full flex-col">
        <header className="flex items-center gap-2.5 border-b border-line-strong px-4 py-2.5">
          <div className="min-w-0 flex-1">
            <h2 className="truncate text-[14.5px] font-semibold">{title}</h2>
            {subtitle && <div className="truncate font-mono text-[11.5px] text-faint">{subtitle}</div>}
          </div>
          {status}
          <button
            type="button"
            aria-label="Close"
            onClick={onClose}
            className="grid size-[30px] shrink-0 place-items-center rounded-lg border border-line text-faint hover:text-ink"
          >
            <Icon name="close" className="size-[15px]" />
          </button>
        </header>
        <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-4 py-3.5">{children}</div>
        {footer && (
          <footer className="flex flex-wrap items-center gap-x-3 gap-y-2 border-t border-line-strong px-4 pt-3 pb-[calc(12px+env(safe-area-inset-bottom))]">
            {footer}
          </footer>
        )}
      </div>
    </dialog>
  )
}
