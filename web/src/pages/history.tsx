import { useInfiniteQuery } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { api, Topic } from '../api'
import type { HistoryEntry } from '../gen/nodekeep/v1/history_pb'
import { Actions, Button, ButtonLink, ChangeButton } from '../ui/action'
import { clock, dayOf, nameOf } from '../ui/format'
import { Empty, Load, Note, Page, Section, Status } from '../ui/parts'
import { runStatuses } from './run-status'

function Entry({ entry }: { entry: HistoryEntry }) {
  const { run } = entry
  const status = run ? runStatuses[run.status] : undefined
  return (
    <li className="border-line flex flex-wrap items-center gap-x-4 gap-y-1 px-4 py-2 not-first:border-t">
      <span className="text-muted w-11">{entry.time && clock(entry.time)}</span>
      <span className="text-muted w-48 truncate max-md:hidden" title={entry.actor}>
        {nameOf(entry.actor)}
      </span>
      <span className="min-w-0 flex-1 basis-56">
        {entry.title}
        <span className="text-muted block font-sans break-words">{run?.summary || entry.detail}</span>
      </span>
      {entry.denied && <Status tone="critical">denied</Status>}
      {status && <Status tone={status.tone}>{run?.undoneByRunId ? 'undone' : status.text}</Status>}
      {run && (
        <Actions>
          {run.canUndo && <ChangeButton word="Undo" subject={run.title} change={{ case: 'undoRun', value: { runId: run.id } }} />}
          <ButtonLink word="Open" to="/runs/$id" params={{ id: run.id }} aria-label={`Open ${run.title}`} />
        </Actions>
      )}
    </li>
  )
}

/** Entries of the same day belong together. They are sorted already. */
function byDay(entries: HistoryEntry[]) {
  const days: { day: string; entries: HistoryEntry[] }[] = []
  for (const entry of entries) {
    const day = entry.time ? dayOf(entry.time) : ''
    const last = days.at(-1)
    if (last?.day === day) last.entries.push(entry)
    else days.push({ day, entries: [entry] })
  }
  return days
}

/** The value once it has not changed for a moment, so that not every key asks the node. */
function useSettled(value: string) {
  const [settled, setSettled] = useState(value)
  useEffect(() => {
    const timer = setTimeout(() => setSettled(value), 250)
    return () => clearTimeout(timer)
  }, [value])
  return settled
}

export function HistoryPage() {
  const [text, setText] = useState('')
  const query = useSettled(text.trim())
  const history = useInfiniteQuery({
    queryKey: ['history', query],
    queryFn: ({ signal, pageParam }) => api.listHistory({ query, pageToken: pageParam }, { signal }),
    initialPageParam: '',
    getNextPageParam: (page) => page.nextPageToken || undefined,
    meta: { topics: [Topic.RUNS] },
  })
  return (
    <Page
      title="History"
      text="Who changed what, and how to take it back."
      actions={
        <input
          type="search"
          aria-label="Find in the history"
          placeholder="Find"
          value={text}
          onChange={(event) => setText(event.target.value)}
          className="border-line bg-surface placeholder:text-muted min-h-9 rounded-[7px] border px-3"
        />
      }
    >
      <Load from={history}>
        {({ pages }) => {
          const entries = pages.flatMap((page) => page.entries)
          const problem = pages[0]?.integrityProblem
          return (
            <>
              {problem && (
                <Note title="Someone has changed the history">
                  Do not trust it until you know why. {problem}. The log of the system has a second copy: journalctl -u nodekeep-agent
                </Note>
              )}
              {entries.length === 0 && <Empty>{query ? 'Nothing matches.' : 'Nothing has happened yet.'}</Empty>}
              {byDay(entries).map(({ day, entries }) => (
                <Section key={day} title={day}>
                  <ul className="card">
                    {entries.map((entry, index) => (
                      <Entry key={index} entry={entry} />
                    ))}
                  </ul>
                </Section>
              ))}
              {history.hasNextPage && (
                <div>
                  <Button word="Show older" onClick={() => void history.fetchNextPage()} disabled={history.isFetchingNextPage} />
                </div>
              )}
            </>
          )
        }}
      </Load>
    </Page>
  )
}
