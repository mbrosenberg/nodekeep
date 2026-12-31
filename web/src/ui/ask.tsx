import { type ReactNode, useCallback, useRef, useState } from 'react'
import type { Plan } from '../gen/nodekeep/v1/change_pb'
import { Button } from './action'
import { AskContext } from './ask-context'

export function AskProvider({ children }: { children: ReactNode }) {
  const [plan, setPlan] = useState<Plan>()
  const dialog = useRef<HTMLDialogElement>(null)
  const cancel = useRef<HTMLButtonElement>(null)
  const answer = useRef<(yes: boolean) => void>(undefined)
  const ask = useCallback(
    (plan: Plan) =>
      new Promise<boolean>((resolve) => {
        answer.current = resolve
        setPlan(plan)
        dialog.current?.showModal()
        // Enter once too often must not lose anything.
        cancel.current?.focus()
      }),
    [],
  )
  const close = (yes: boolean) => {
    answer.current?.(yes)
    dialog.current?.close()
  }
  return (
    <AskContext value={ask}>
      {children}
      {/* Escape closes it too. A second answer changes nothing. */}
      <dialog ref={dialog} aria-labelledby="question" onClose={() => close(false)} className="raised text-bone-1 m-auto w-[min(30rem,calc(100vw-2rem))] p-6 backdrop:bg-ground-0/70">
        <h2 id="question" className="type-heading">
          {plan?.title}?
        </h2>
        {plan?.warnings.map((warning) => (
          <p key={warning} className="type-sentence text-bone-2 mt-2">
            {warning}
          </p>
        ))}
        <div className="mt-5 flex gap-2">
          <Button word="Continue" onClick={() => close(true)} />
          <Button ref={cancel} word="Cancel" onClick={() => close(false)} />
        </div>
      </dialog>
    </AskContext>
  )
}
