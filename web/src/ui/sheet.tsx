import { type ReactNode, type RefObject, useEffect, useLayoutEffect, useRef } from 'react'

interface SheetProps {
  id: string
  label: string
  /** What has opened it, if that gets the keyboard back also after something else had it. */
  opener?: RefObject<HTMLElement | null>
  /** Leaves the space at the sides and the scrolling to what is in it. */
  bare?: boolean
  onClose: () => void
  children: ReactNode
}

/** Rises from the bottom of a phone, and leaves the bar there free. */
export function Sheet({ id, label, opener, bare, onClose, children }: SheetProps) {
  const sheet = useRef<HTMLDivElement>(null)
  // At the end, this still runs while the sheet is there and has the focus.
  useLayoutEffect(() => {
    const [own, before] = [sheet.current, opener?.current ?? (document.activeElement as HTMLElement | null)]
    own?.focus()
    // The page behind the sheet stays where it is.
    document.documentElement.style.overflow = 'hidden'
    return () => {
      document.documentElement.style.overflow = ''
      if (own?.contains(document.activeElement)) before?.focus()
    }
  }, [opener])
  useEffect(() => {
    const press = (event: KeyboardEvent) => {
      if (event.key === 'Escape') onClose()
    }
    window.addEventListener('keydown', press)
    return () => window.removeEventListener('keydown', press)
  }, [onClose])
  return (
    <>
      <div onClick={onClose} className="bg-ground-0/60 fixed inset-0 z-30" />
      <div ref={sheet} id={id} role="dialog" aria-label={label} tabIndex={-1} className={`bg-ground-2 fixed inset-x-0 bottom-0 z-30 flex h-[88dvh] animate-sheet flex-col rounded-t-[12px] pt-2 pb-[calc(57px+env(safe-area-inset-bottom))] [:root:has([data-run-line])_&]:pb-[calc(101px+env(safe-area-inset-bottom))] outline-none ${bare ? 'overflow-hidden' : 'overflow-y-auto overscroll-contain px-4'}`}>
        <span aria-hidden="true" className="bg-rule-2 mb-3 h-1 w-9 flex-none self-center rounded-full" />
        {children}
      </div>
    </>
  )
}
