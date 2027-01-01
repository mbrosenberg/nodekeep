import { timestampFromMs, timestampMs } from '@bufbuild/protobuf/wkt'
import { useInfiniteQuery } from '@tanstack/react-query'
import { useSearch } from '@tanstack/react-router'
import { useState } from 'react'
import { api, Topic, useCall } from '../api'
import { HistoryOutcome, type GetHistoryOverviewResponse, type ListHistoryResponse } from '../gen/nodekeep/v1/history_pb'
import { ButtonLink, Filters } from '../ui/action'
import { ChoiceField, SearchField } from '../ui/form'
import { nameOf } from '../ui/format'
import { scheduler } from '../runs'
import { type LaneMark, Lanes } from '../ui/lanes'
import { Load, Note, Page } from '../ui/parts'
import { FilterRow } from '../ui/table-parts'
import { useSettled } from '../ui/use-settled'
import { useShow } from '../ui/way-back'
import { type HistoryFilter, historyParts, historySpans } from './history-filter'
import { daysOf } from './history-rows'
import { HistoryTable } from './history-table'
import { SecretReads } from './secret-reads'

const day = 86_400_000
/** The days from which a picture can still show something. */
const pictured = 30

const daysAgo = (days?: number) => (days ? timestampFromMs(Date.now() - days * day) : undefined)

const outcomes: Record<HistoryOutcome, LaneMark['kind']> = {
  [HistoryOutcome.UNSPECIFIED]: 'mark',
  [HistoryOutcome.DONE]: 'mark',
  [HistoryOutcome.NOTHING_NEW]: 'short',
  [HistoryOutcome.FAILED]: 'wrong',
  [HistoryOutcome.RUNNING]: 'running',
}

/** What has happened when. */
function Picture({ overview: { marks }, days, now }: { overview: GetHistoryOverviewResponse; days: number; now: number }) {
  return (
    <Lanes
      title={`The last ${days} days`}
      note={marks.some(({ outcome }) => outcome === HistoryOutcome.NOTHING_NEW) && <span>A short mark is a job run that found nothing new.</span>}
      from={now - days * day}
      to={now}
      lanes={historyParts.slice(1).map(({ title, kind }) => ({
        title,
        // What failed lies above what did not.
        marks: marks
          .filter((mark) => mark.kind === kind && mark.time)
          .map(({ time, outcome }) => ({ at: outcome === HistoryOutcome.RUNNING ? now : time ? timestampMs(time) : now, kind: outcomes[outcome] }))
          .toSorted((a, b) => Number(a.kind === 'wrong') - Number(b.kind === 'wrong')),
      }))}
    />
  )
}

export function HistoryPage() {
  const filter = useSearch({ from: '/history' })
  const { text = '', show: shown, who, span } = filter
  const show = useShow<HistoryFilter>()
  const part = historyParts.find((part) => part.show === shown) ?? historyParts[0]
  const { days } = historySpans.find((option) => option.span === span) ?? historySpans[0]
  const length = days ?? pictured
  const overview = useCall(['history-overview', length], (signal) => api.getHistoryOverview({ days: length }, { signal }), { topics: [Topic.RUNS], every: 60 })
  const query = useSettled(text.trim())
  const history = useInfiniteQuery({
    queryKey: ['history', query, part.kind, who, days],
    queryFn: ({ signal, pageParam }) =>
      api.listHistory({ query, kind: part.kind, actor: who, sinceTime: daysAgo(days), pageToken: pageParam, pageSize: 100 }, { signal }),
    initialPageParam: '',
    getNextPageParam: (page) => page.nextPageToken || undefined,
    meta: { topics: [Topic.RUNS] },
    enabled: shown !== 'secrets',
  })
  const problem = history.data?.pages[0]?.integrityProblem
  const people = (overview.data?.actors ?? []).filter((actor) => actor !== scheduler)
  return (
    <Page title="History" text={`Who changed what, and how to take it back.${history.data && !problem ? ' Nobody has altered it.' : ''}`}>
      {problem && (
        <Note title="Somebody has altered the history" action={<ButtonLink word="Open logs" to="/nodes/services/$name" params={{ name: 'nodekeep-agent' }} />}>
          Do not trust it until you know why. {problem}. The log of nodekeep-agent has a second copy.
        </Note>
      )}
      {overview.data && <Picture overview={overview.data} days={length} now={overview.dataUpdatedAt} />}
      <div className="flex flex-col gap-2">
        <FilterRow>
          <SearchField title="Find in the history" value={text} onChange={(text) => show({ text: text || undefined })} />
          <Filters label="Show" filters={historyParts} chosen={historyParts.indexOf(part)} onChoose={(index) => show({ show: historyParts[index]?.show, problems: undefined })} />
          {shown !== 'secrets' && (
            <>
              <ChoiceField title="Who" none="Everyone" value={who} onChange={(who) => show({ who })} groups={[['', people.map((actor) => [actor, nameOf(actor)])]]} />
              <ChoiceField title="Time" none={historySpans[0].title} value={span} onChange={(span) => show({ span: historySpans.find((option) => option.span === span)?.span })} groups={[['', historySpans.slice(1).map(({ title, span }) => [span ?? '', title])]]} />
            </>
          )}
        </FilterRow>
        {shown === 'secrets' ? (
          <SecretReads text={query} problems={filter.problems} onProblems={(problems) => show({ problems: problems || undefined })} />
        ) : (
          <Load from={history} waiting={<HistoryTable label="History" rows={undefined} empty="" />}>
            {({ pages }) => <Entries key={`${query} ${shown} ${who}`} pages={pages} isSearch={query !== ''} more={history.hasNextPage ? () => void history.fetchNextPage() : undefined} />}
          </Load>
        )}
      </div>
    </Page>
  )
}

function Entries({ pages, isSearch, more }: { pages: ListHistoryResponse[]; isSearch: boolean; more?: () => void }) {
  const [opened, setOpened] = useState<string[]>([])
  const entries = pages.flatMap((page) => page.entries)
  return (
    <HistoryTable
      label="History"
      rows={entries}
      // Whoever looks for something wants to see it.
      groups={daysOf(entries, isSearch ? 'all' : opened)}
      empty="Nothing matches."
      onUnfold={(day) => setOpened([...opened, day])}
      more={more}
    />
  )
}
