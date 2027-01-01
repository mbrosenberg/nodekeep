import { type ReactNode, useEffect, useRef } from 'react'
import { createPortal } from 'react-dom'
import { LinkButton } from './action'
import { SaveOrCancel } from './form'
import { PanelFrame } from './panel-frame'
import { useFormHost, usePanel } from './panel-state'
import { Note } from './parts'
import type { useForm } from './propose'
import { isWide } from './use-wide'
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
  const { show } = usePanel()
  useEffect(() => {
    // On a phone, the keyboard would cover most of it at once.
    if (host && isWide()) form.current?.querySelector<HTMLElement>('input:not([type=radio]:not(:checked)), select, textarea')?.focus()
  }, [host])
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
          {failed && !propose.isPending && (
            <Note title="This did not work" action={<LinkButton onClick={() => show(failed.id)}>Show what happened</LinkButton>}>
              {failed.summary}
            </Note>
          )}
          {children}
        </PanelFrame>
      </form>,
      host,
    )
  )
}
