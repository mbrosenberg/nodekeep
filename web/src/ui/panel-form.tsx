import { type ReactNode, useEffect, useRef } from 'react'
import { createPortal } from 'react-dom'
import { SaveOrCancel } from './form'
import { FormFailure } from './form-failure'
import { PanelFrame } from './panel-frame'
import { useFormHost, useShownRun } from './panel-state'
import { Load, type Loaded } from './parts'
import type { useForm } from './propose'
import { isWide } from './use-wide'
import { useLeave } from './way-back'
import type { Word } from './words'

interface InPanelProps {
  title: string
  leave: () => void
  foot?: ReactNode
  children: ReactNode
}

/** Shows a part of the open page in the panel, next to the page that it belongs to. */
export function InPanel({ title, leave, foot, children }: InPanelProps) {
  const host = useFormHost(leave)
  return (
    host &&
    createPortal(
      <PanelFrame title={title} foot={foot} onClose={leave}>
        {children}
      </PanelFrame>,
      host,
    )
  )
}

interface LoadInPanelProps<T> {
  title: string
  /** The page that a form is next to. */
  next: Parameters<typeof useLeave>[0]
  from: Loaded<T>
  /** The form. It has a panel of its own. */
  children: (data: T) => ReactNode
}

/** Shows a form once there is what it needs, and until then why that is not there. */
export function LoadInPanel<T>({ title, next, from, children }: LoadInPanelProps<T>) {
  const leave = useLeave(next)
  if (from.data !== undefined) return children(from.data)
  return (
    <InPanel title={title} leave={leave}>
      <Load from={from}>{() => null}</Load>
    </InPanel>
  )
}

interface PanelFormProps {
  /** What it adds or changes. */
  title: string
  form: Pick<ReturnType<typeof useForm>, 'propose' | 'cancel' | 'failed'>
  /** What it does, if that is not to save something. */
  word?: Word
  disabled?: boolean
  onSubmit: () => void
  children: ReactNode
}

/** A form of a few fields. The run that saves it takes its place, and it comes back if that fails. */
export function PanelForm({ title, form: { propose, cancel, failed }, word, disabled, onSubmit, children }: PanelFormProps) {
  const host = useFormHost(cancel)
  const form = useRef<HTMLFormElement>(null)
  // A run stands in its place, such as the one that saves it.
  const isShown = useShownRun() === undefined
  useEffect(() => {
    // On a phone, the keyboard would cover most of it at once.
    if (host && isShown && isWide()) form.current?.querySelector<HTMLElement>('input:not([type=radio]:not(:checked)), select, textarea')?.focus()
  }, [host, isShown])
  return (
    host &&
    createPortal(
      <form
        ref={form}
        aria-label={title}
        className="flex min-h-0 flex-1 flex-col"
        onSubmit={(event) => {
          event.preventDefault()
          onSubmit()
        }}
      >
        <PanelFrame title={title} onClose={cancel} foot={<SaveOrCancel word={word} cancel={cancel} disabled={disabled} pending={propose.isPending} />}>
          <FormFailure failed={failed} pending={propose.isPending} />
          {children}
        </PanelFrame>
      </form>,
      host,
    )
  )
}
