import { useLayoutEffect, useRef, type ReactNode } from 'react'

interface Props {
  title: string
  className: string
  /** Set to false if a click next to the dialog would lose what the user has entered. */
  closeOnBackdrop?: boolean
  /** Asks to close the dialog. It stays open for as long as it is rendered. */
  onClose: () => void
  children: ReactNode
}

/** A modal dialog without a design of its own. */
export function Dialog({ title, className, closeOnBackdrop = true, onClose, children }: Props) {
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
        // React passes the event of a dialog inside this one on, although the browser does not.
        if (event.target !== event.currentTarget) return
        event.preventDefault()
        onClose()
      }}
      // A second Escape closes the element even if onCancel prevents it.
      onClose={({ target, currentTarget: element }) => target === element && element.isConnected && !element.open && element.showModal()}
      // Only clicks on the backdrop reach the dialog element itself.
      onClick={(event) => closeOnBackdrop && event.target === event.currentTarget && onClose()}
      className={`bg-surface-2 text-ink backdrop:bg-canvas/60 ${className}`}
    >
      {children}
    </dialog>
  )
}
