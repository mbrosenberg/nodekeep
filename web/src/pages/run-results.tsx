import { Link } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import type { HistoryEntry } from '../gen/nodekeep/v1/history_pb'
import { Actions, RetryButton } from '../ui/action'
import { tookOf } from '../ui/format'
import { Mark } from '../ui/mark'
import type { NodeTime } from '../ui/node-time'
import { type Column, Table } from '../ui/table'
import { RunDetail } from './history-table'
import { keyOfRow } from './history-rows'
import { outcomeOf } from './run-end'

/** What has come out of a run, in a sentence. */
function OutcomeCell({ entry: { run } }: { entry: HistoryEntry }) {
  if (!run) return null
  const { mark, title, reason, back } = outcomeOf(run)
  return (
    <span className="flex items-baseline gap-2">
      <Mark kind={mark} />
      <span className="min-w-0 break-words">
        {reason ? <span className="font-semibold">{title}: </span> : <span className="text-bone-2">{title} </span>}
        <span className="text-bone-2">{[reason, back].filter(Boolean).join(' ')}</span>
      </span>
    </span>
  )
}

interface RunResultsProps {
  runs: readonly HistoryEntry[] | undefined
  time: NodeTime
  /** Says who or what has started a run, for a list in which that differs. */
  startedBy?: (entry: HistoryEntry) => ReactNode
  /** Whether trying again makes sense now. */
  retry?: boolean
}

/** How the last runs of something have ended. Each opens in place. */
export function RunResults({ runs, time, startedBy, retry = true }: RunResultsProps) {
  const columns: Column<HistoryEntry>[] = [
    { title: 'When', stack: 'name', width: startedBy ? 180 : 220, keep: true, cell: ({ run }) => run?.startTime && <span className="type-mono">{time.when(run.startTime)}</span> },
    { title: 'Took', stack: 'side', width: 95, keep: true, cell: ({ run }) => <span className="text-bone-2">{run && tookOf(run.startTime, run.endTime)}</span> },
    { title: 'Outcome', stack: 'line', width: startedBy ? 560 : 660, cell: (entry) => <OutcomeCell entry={entry} /> },
    { title: '', width: 95, keep: true, cell: ({ run }) => run && <Actions>{retry && run.canRetry && <RetryButton run={run.id} subject={`${run.title}, ${run.startTime ? time.when(run.startTime) : ''}`} />}</Actions> },
  ]
  if (startedBy) columns.splice(1, 0, { title: 'Started by', stack: 'fact', width: 200, cell: (entry) => <span className="text-bone-2">{startedBy(entry)}</span> })
  return (
    <Table
      compact
      label="Results"
      columns={columns}
      rows={runs}
      rowKey={keyOfRow}
      empty="It never ran."
      detail={{
        can: ({ run }) => run?.endTime !== undefined,
        label: ({ run }) => `Details: ${run?.startTime ? time.when(run.startTime) : ''}`,
        of: ({ run }) =>
          run && (
            <div className="flex max-w-[640px] flex-col gap-4 pt-3">
              <RunDetail
                run={run.id}
                more={
                  <Link to="/history" search={{ open: run.id, span: 'all' }} className="link target">
                    Show in History
                  </Link>
                }
              />
            </div>
          ),
      }}
    />
  )
}
