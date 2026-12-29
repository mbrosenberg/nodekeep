import type { ReactNode } from 'react'
import { Dialog } from './Dialog'
import { Icon, type IconName } from './Icon'

interface Props {
  title: string
  icon: IconName
  /** The choices of the user. */
  footer: ReactNode
  onClose: () => void
  children: ReactNode
}

/** A question in the middle of the page. */
export function Modal({ title, icon, footer, onClose, children }: Props) {
  return (
    <Dialog title={title} onClose={onClose} className="m-auto w-[min(440px,calc(100vw-28px))] rounded-2xl border border-line-strong shadow-[0_24px_64px_rgba(0,0,0,.5)]">
      <div className="p-5">
        <div className="mb-3 flex items-center gap-3">
          <span className="grid size-[38px] shrink-0 place-items-center rounded-xl bg-muted/13 text-slate-300">
            <Icon name={icon} className="size-5" />
          </span>
          <h2 className="text-[15.5px] font-semibold">{title}</h2>
        </div>
        <div className="flex flex-col gap-2.5 text-[13px] text-muted">{children}</div>
        <div className="mt-5 flex flex-wrap justify-end gap-2">{footer}</div>
      </div>
    </Dialog>
  )
}
