import type { ReactNode } from 'react'
import { Dialog } from './Dialog'
import { Icon } from './Icon'
import { iconButton } from './ui'

interface Props {
  title: string
  subtitle?: ReactNode
  /** Shown next to the title. */
  status?: ReactNode
  /** Actions that stay visible at the bottom. */
  footer?: ReactNode
  /** Set to false if a click next to the drawer would lose what the user has entered. */
  closeOnBackdrop?: boolean
  onClose: () => void
  children: ReactNode
}

/** A panel at the side of the page, or a full page on small screens. */
export function Drawer({ title, subtitle, status, footer, closeOnBackdrop, onClose, children }: Props) {
  return (
    <Dialog
      title={title}
      closeOnBackdrop={closeOnBackdrop}
      onClose={onClose}
      className="fixed inset-y-0 right-0 left-auto m-0 h-dvh max-h-none w-full max-w-none motion-safe:animate-drawer lg:w-[580px] lg:border-l lg:border-line-strong"
    >
      <div className="flex h-full flex-col">
        <header className="flex min-h-[60px] items-center gap-2.5 border-b border-line px-4 py-2.5 lg:px-5">
          <div className="min-w-0 flex-1">
            {/* A full page has less room than a panel: there the title wraps, so that it stays readable next to the status. */}
            <h2 className="text-[15px] font-semibold tracking-[-0.01em] [overflow-wrap:anywhere] lg:truncate">{title}</h2>
            {subtitle && <div className="truncate font-mono text-[11.5px] text-faint">{subtitle}</div>}
          </div>
          {status}
          <button
            type="button"
            aria-label="Close"
            onClick={onClose}
            className={`${iconButton} border-line text-faint hover:text-ink`}
          >
            <Icon name="close" className="size-[15px]" />
          </button>
        </header>
        <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-4 py-4 lg:px-5">{children}</div>
        {footer && (
          <footer className="flex flex-wrap items-center gap-x-3 gap-y-2 border-t border-line px-4 pt-3 pb-[calc(12px+env(safe-area-inset-bottom))] lg:px-5">
            {footer}
          </footer>
        )}
      </div>
    </Dialog>
  )
}
