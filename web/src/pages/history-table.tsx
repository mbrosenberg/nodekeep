import type { ReactNode } from 'react'
import { messageOf } from '../api'
import { type Run, RunStatus } from '../gen/nodekeep/v1/change_pb'
import { type HistoryEntry, HistoryKind } from '../gen/nodekeep/v1/history_pb'
import { scheduler, stepText } from '../runs'
import { Actions, Button, ButtonLink, LinkButton, UndoButton } from '../ui/action'
import { clock, nameOf, when } from '../ui/format'
import { RunLink } from '../ui/live'
import { Note, Status, Waiting } from '../ui/parts'
import { useRetry } from '../ui/propose'
import { runStatuses } from '../ui/run-status'
import { type Column, type Rows, Table } from '../ui/table'
import { useWatchedRun } from '../watch-run'
import { type HistoryRow, isFold, jobOf, keyOfRow } from './history-rows'
import { useLogParts } from './log-parts'
import { Differences, RunOutput, RunSteps } from './run-parts'
import { useJobs } from './use-automation'
import { Warnings } from './warnings'

const isRunning = ({ run }: HistoryEntry) => run?.status === RunStatus.RUNNING

function What({ entry }: { entry: HistoryEntry }) {
  const { run, title, detail } = entry
  const more = detail || run?.summary
  return (
    <span className="line-clamp-3 break-words">
      {run && isRunning(entry) ? (
        // The panel shows how it goes on.
        <RunLink id={run.id} className="text-bone-1 font-semibold hover:underline">
          {title}
        </RunLink>
      ) : (
        <span className="font-semibold">{title}</span>
      )}
      {more && (
        // One that is a sentence of its own does not go on with the title.
        <span className="text-bone-2">
          {/^\p{Lu}/u.test(more) && '.'} {more}
        </span>
      )}
    </span>
  )
}

function Result({ entry: { run, denied, kind } }: { entry: HistoryEntry }) {
  if (denied) return <Status mark="wrong">denied</Status>
  if (!run) return null
  if (run.status === RunStatus.RUNNING) return <Status mark="running">{stepText(run) || 'running'}</Status>
  const { mark, text } = runStatuses[run.status]
  if (run.undoneByRunId) return <Status mark={mark}>undone</Status>
  return <Status mark={mark}>{kind === HistoryKind.TERMINAL && run.status === RunStatus.SUCCEEDED ? 'recorded' : text}</Status>
}

function RetryButton({ run }: { run: Run }) {
  const retry = useRetry()
  return <Button word="Try again" label={`Try again: ${run.title}`} disabled={retry.isPending} onClick={() => retry.mutate(run.id)} />
}

function EntryActions({ entry }: { entry: HistoryEntry }) {
  const { run, kind } = entry
  if (!run || isRunning(entry)) return null
  return (
    <Actions>
      {run.canRetry && <RetryButton run={run} />}
      {run.canUndo && <UndoButton run={run} kind="plain" />}
      {kind === HistoryKind.TERMINAL && run.status === RunStatus.SUCCEEDED && <ButtonLink word="Show" label={`Show the recording of ${run.title}`} to="/nodes/terminal/$id" params={{ id: run.id }} />}
    </Actions>
  )
}

/** What a run has done, step by step. */
function Detail({ run: id }: { run: string }) {
  const { run, lines, crashes, error } = useWatchedRun(id)
  const { warnings, rest } = useLogParts(lines, run)
  if (!run) return error ? <Note title="This cannot be loaded">{messageOf(error)}</Note> : <Waiting />
  return (
    <>
      <RunSteps run={run} />
      <Differences differences={run.differences} />
      {warnings.length > 0 && (
        <div className="rows">
          <Warnings warnings={warnings} />
        </div>
      )}
      <RunOutput name={run.title} lines={rest} crashes={crashes} live={false} />
    </>
  )
}

type HistoryTableProps = Rows<HistoryRow> & {
  label: string
  /** Tells to show the day too, for a list without titles for days. */
  dated?: boolean
  empty: ReactNode
  /** Shows the runs of a day that have found nothing new. */
  onUnfold?: (day: string) => void
  more?: () => void
}

/** What has happened, one line each. A run opens, and shows its steps. */
export function HistoryTable({ label, dated = false, empty, onUnfold, more, ...rows }: HistoryTableProps) {
  const jobs = useJobs().data?.jobs ?? []
  const columns: Column<HistoryRow>[] = [
    { title: 'When', stack: 'fact', width: dated ? 148 : 88, keep: true, cell: (row) => !isFold(row) && row.time && <span className="type-mono text-bone-3 leading-4 whitespace-nowrap">{dated ? when(row.time) : clock(row.time)}</span> },
    {
      title: 'Who',
      stack: 'fact',
      width: 168,
      cell: (row) =>
        isFold(row) ? (
          <span className="text-bone-3">Jobs</span>
        ) : (
          <span className="text-bone-2 break-words">
            {row.actor === scheduler ? (
              <>
                <span className="text-bone-3">Job</span> {jobOf(row, jobs)}
              </>
            ) : (
              nameOf(row.actor)
            )}
          </span>
        ),
    },
    { title: 'What', stack: 'name', width: dated ? 524 : 584, cell: (row) => (isFold(row) ? <span className="text-bone-3">{row.text}</span> : <What entry={row} />) },
    { title: 'Result', stack: 'side', width: 140, cell: (row) => !isFold(row) && <Result entry={row} /> },
    {
      title: '',
      width: 140,
      cell: (row) =>
        isFold(row) ? (
          <span className="flex min-h-7 items-center justify-end">
            <LinkButton aria-label={`Show the runs of ${row.fold} that found nothing new`} onClick={() => onUnfold?.(row.fold)}>
              Show
            </LinkButton>
          </span>
        ) : (
          <EntryActions entry={row} />
        ),
    },
  ]
  return (
    <Table
      compact
      label={label}
      columns={columns}
      {...rows}
      rowKey={keyOfRow}
      empty={empty}
      more={more}
      detail={{
        can: (row) => !isFold(row) && row.run !== undefined && !isRunning(row),
        label: (row) => (isFold(row) ? '' : `Details: ${row.title}`),
        of: (row) =>
          !isFold(row) &&
          row.run && (
            <div className="flex max-w-[560px] flex-col gap-4 pt-1 [&>ol:first-child]:border-t-0">
              <Detail run={row.run.id} />
            </div>
          ),
      }}
    />
  )
}
