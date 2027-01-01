import { useInfiniteQuery } from '@tanstack/react-query'
import { useSearch } from '@tanstack/react-router'
import { api, Topic } from '../api'
import type { HistoryEntry } from '../gen/nodekeep/v1/history_pb'
import { Actions, Button, ButtonLink, ChangeButton, Filters } from '../ui/action'
import { SearchField } from '../ui/form'
import { clock, dayOf, nameOf, when } from '../ui/format'
import { Empty, Load, Note, Page, Rows, Section, Status } from '../ui/parts'
import { useSettled } from '../ui/use-settled'
import { useShow } from '../ui/way-back'
import { runStatuses } from './run-status'
import { SecretReads } from './secret-reads'

/** One line of the history. dated tells to show the day too, for a list without titles for days. */
export function Entry({ entry, dated = false }: { entry: HistoryEntry; dated?: boolean }) {
  const { run } = entry
  const status = run ? runStatuses[run.status] : undefined
  return (
    <li className="flex flex-wrap items-baseline gap-x-4 gap-y-1 py-2.5">
      <span className={`type-mono text-bone-3 ${dated ? 'w-32' : 'w-11'}`}>{entry.time && (dated ? when(entry.time) : clock(entry.time))}</span>
      <span className="text-bone-3 w-48 truncate max-md:hidden" title={entry.actor}>
        {nameOf(entry.actor)}
      </span>
      <span className="min-w-0 flex-1 basis-56">
        {entry.title}
        <span className="second-line max-h-40 overflow-y-auto break-words">{entry.detail || run?.summary}</span>
      </span>
      <span className="ml-auto flex items-center gap-4">
        {entry.denied && <Status mark="wrong">denied</Status>}
        {status && <Status mark={status.mark}>{run?.undoneByRunId ? 'undone' : status.text}</Status>}
        {run && (
          <Actions>
            {run.canUndo && <ChangeButton word="Undo" subject={run.title} change={{ case: 'undoRun', value: { runId: run.id } }} />}
            <ButtonLink word="Open" to="/runs/$id" params={{ id: run.id }} aria-label={`Open ${run.title}`} />
          </Actions>
        )}
      </span>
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

const parts = [{ title: 'Changes' }, { title: 'Secret reads', show: 'secrets' }] as const

export function HistoryPage() {
  const { text = '', show: shown, problems } = useSearch({ from: '/history' })
  const show = useShow<{ text: string; show: 'secrets'; problems: true }>()
  return (
    <Page
      title="History"
      text="Who changed what, and how to take it back."
      actions={!shown && <SearchField title="Find in the history" value={text} onChange={(text) => show({ text: text || undefined })} />}
    >
      <div>
        <Filters label="Show" filters={parts} chosen={shown ? 1 : 0} onChoose={(index) => show({ show: index === 1 ? 'secrets' : undefined, text: undefined, problems: undefined })} />
      </div>
      {shown ? <SecretReads problems={problems} onProblems={(problems) => show({ problems: problems || undefined })} /> : <Changes text={text} />}
    </Page>
  )
}

function Changes({ text }: { text: string }) {
  const query = useSettled(text.trim())
  const history = useInfiniteQuery({
    queryKey: ['history', query],
    queryFn: ({ signal, pageParam }) => api.listHistory({ query, pageToken: pageParam }, { signal }),
    initialPageParam: '',
    getNextPageParam: (page) => page.nextPageToken || undefined,
    meta: { topics: [Topic.RUNS] },
  })
  return (
    <Load from={history}>
      {({ pages }) => {
        const entries = pages.flatMap((page) => page.entries)
        const problem = pages[0]?.integrityProblem
        return (
          <>
            {problem && (
              <Note title="Someone has changed the history" action={<ButtonLink word="Open logs" to="/nodes/services/$name" params={{ name: 'nodekeep-agent' }} />}>
                Do not trust it until you know why. {problem}. The log of nodekeep-agent has a second copy.
              </Note>
            )}
            {entries.length === 0 && <Empty>{query ? 'Nothing matches.' : 'Nothing has happened yet.'}</Empty>}
            {byDay(entries).map(({ day, entries }) => (
              <Section key={day} title={day}>
                <Rows label={day}>
                  {entries.map((entry, index) => (
                    <Entry key={index} entry={entry} />
                  ))}
                </Rows>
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
  )
}
