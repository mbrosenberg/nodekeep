import { RunStatus } from '../gen/nodekeep/v1/change_pb'
import { stepOf, useActivity } from '../runs'
import { receiptText, useLastReceipt } from './receipts'

/** Tells somebody who cannot see the page what goes on, step by step, and how it ends. */
export function Announcer() {
  const { running, last } = useActivity()
  const receipt = useLastReceipt()
  const run = running.at(-1)
  const step = run ? stepOf(run) : 0
  const news = receipt ? receiptText(receipt) : run ? `${run.title}, step ${step} of ${run.steps.length}: ${run.steps[step - 1]?.title ?? ''}` : last && last.status !== RunStatus.FAILED ? `${last.title}: ${last.summary}` : ''
  return (
    <div className="sr-only">
      <p role="status" aria-label="Activity">
        {news}
      </p>
      <p role="alert">{last?.status === RunStatus.FAILED && `${last.title} has failed. ${last.summary}`}</p>
    </div>
  )
}
