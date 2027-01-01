import type { ReactNode } from 'react'
import { useWide } from './use-wide'
import { Icon } from './icons'
import { IconButton } from './icon-button'
import { allRuns, usePanel } from './panel-state'

interface PanelFrameProps {
  /** What it shows, or nothing for the list of all runs. */
  title?: string
  /** What stays at the bottom while the rest scrolls. */
  foot?: ReactNode
  /** Closes it in another way than a run. */
  onClose?: () => void
  children: ReactNode
}

/** What stays at the bottom of the panel. */
export const PanelFoot = ({ children }: { children: ReactNode }) => <div className="border-rule-1 flex min-h-16 flex-none items-center gap-4 border-t px-6 py-3 max-md:px-4">{children}</div>

/** What the panel has around a run, a form, or the list of all runs. On a phone, it is a sheet without a button to close it. */
export function PanelFrame({ title, foot, onClose, children }: PanelFrameProps) {
  const { show, close } = usePanel()
  const wide = useWide()
  return (
    <>
      <div className="border-rule-1 flex h-12 flex-none items-center gap-1.5 border-b pr-3 pl-6 max-md:h-auto max-md:border-none max-md:px-4 max-md:pt-1">
        {title !== undefined && wide && (
          <>
            <button type="button" onClick={() => show(allRuns)} className="text-bone-3 hover:text-bone-1">
              Activity
            </button>
            <Icon name="chevron" size={12} className="text-bone-3" />
          </>
        )}
        <h2 className="type-heading min-w-0 truncate max-md:whitespace-normal">{title ?? 'Activity'}</h2>
        {wide && <IconButton icon="close" title="Close" aria-label="Close the panel" className="ml-auto" onClick={onClose ?? close} />}
      </div>
      <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto overscroll-contain px-6 pt-5 pb-6 max-md:px-4 max-md:pt-2">{children}</div>
      {foot && <PanelFoot>{foot}</PanelFoot>}
    </>
  )
}
