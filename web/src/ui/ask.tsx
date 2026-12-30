import { type ReactNode, useCallback, useRef, useState } from 'react'
import type { Plan } from '../gen/nodekeep/v1/change_pb'
import { Button } from './action'
import { AskContext } from './ask-context'

export function AskProvider({ children }: { children: ReactNode }) {
  const [plan, setPlan] = useState<Plan>()
  const dialog = useRef<HTMLDialogElement>(null)
  const answer = useRef<(yes: boolean) => void>(undefined)
  const ask = useCallback(
    (plan: Plan) =>
      new Promise<boolean>((resolve) => {
        answer.current = resolve
        setPlan(plan)
        dialog.current?.showModal()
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
      <dialog ref={dialog} aria-labelledby="question" onClose={() => close(false)} className="card text-ink m-auto w-[min(30rem,calc(100vw-2rem))] p-5 font-sans backdrop:bg-black/70">
        <h2 id="question" className="text-base">
          {plan?.title}?
        </h2>
        {plan?.warnings.map((warning) => (
          <p key={warning} className="text-muted mt-2 text-sm">
            {warning}
          </p>
        ))}
        <div className="mt-5 flex justify-end gap-3">
          <Button word="Cancel" onClick={() => close(false)} />
          <Button word="Continue" onClick={() => close(true)} />
        </div>
      </dialog>
    </AskContext>
  )
}
