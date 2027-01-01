import { timestampFromMs, timestampMs } from '@bufbuild/protobuf/wkt'
import { Link } from '@tanstack/react-router'
import { useMemo } from 'react'
import { api, Topic, useCall } from '../api'
import { areaNames, areas } from '../areas'
import { useOverview } from '../areas/use-overview'
import type { ListHistoryResponse } from '../gen/nodekeep/v1/history_pb'
import type { NodeOverview } from '../gen/nodekeep/v1/overview_pb'
import { useActivity } from '../runs'
import { ButtonLink, Slot, UndoButton } from '../ui/action'
import { DayPicture } from '../ui/day-picture'
import { count, when } from '../ui/format'
import { Ledger } from '../ui/ledger'
import { Literals } from '../ui/literals'
import { Mark } from '../ui/mark'
import { Load, Page, Section } from '../ui/parts'
import { useWide } from '../ui/use-wide'
import { AreaLine } from './area-line'
import { type Happening, happeningOf } from './happenings'
import { useJobs } from './use-automation'
import { useSamples } from './use-samples'

const day = 86_400_000
/** More than that is for the history. */
const most = 60
const listed = 6

/** What has happened lately, without the runs of jobs that found nothing new. */
function useHappenings(pageSize: number) {
  // Not below 'history', where the second part is what somebody searches for. A sign-in is no run, and nobody tells of the use of a terminal.
  const history = useCall(['latest-history', pageSize], (signal) => api.listHistory({ pageSize, onlyNews: true }, { signal }), { topics: [Topic.RUNS, Topic.PEOPLE], every: 60, keep: true })
  const jobs = useJobs().data?.jobs
  const happenings = useMemo(() => history.data?.entries.map((entry) => happeningOf(entry, jobs ?? [])).filter((happening) => happening !== undefined) ?? [], [history.data, jobs])
  return { history, happenings }
}

export function OverviewPage() {
  const overview = useOverview()
  const { running } = useActivity()
  const wide = useWide()
  // Only the picture needs more than the list shows.
  const { history, happenings } = useHappenings(wide ? most : listed)
  const { checkTime, node } = overview.data ?? {}
  return (
    <Page title="Overview" text={node && `${window.location.hostname} on ${node.hostName}. ${checkTime ? `Checked ${when(checkTime)}.` : ''}`}>
      {/* A phone has no space for a whole day. The page of the node has the load there too. */}
      {wide && <LastDay node={node} happenings={happenings} />}
      <div className="@container md:mt-4">
        <div className="grid items-start gap-x-16 gap-y-10 @min-[1040px]:grid-cols-[minmax(0,1fr)_336px]">
          <Section title="Now">
            <Load from={overview}>
              {(all) => (
                <Ledger label="Now">
                  {areaNames.map((name) => (
                    <AreaLine key={name} area={areas[name]} all={all} running={running} />
                  ))}
                </Ledger>
              )}
            </Load>
          </Section>
          <Section title="What changed" actions={<ButtonLink word="Show all" label="Show the whole history" to="/history" />}>
            <Load from={history}>{(known) => <Changes known={known} happenings={happenings.slice(0, listed)} />}</Load>
          </Section>
        </div>
      </div>
    </Page>
  )
}

function LastDay({ node, happenings }: { node?: NodeOverview; happenings: Happening[] }) {
  const samples = useSamples()
  const now = samples.dataUpdatedAt
  const points = useMemo(() => samples.data?.samples.flatMap(({ time, cpuPercent }) => (time ? [[timestampMs(time), cpuPercent] as const] : [])) ?? [], [samples.data])
  const events = useMemo(() => happenings.filter(({ time }) => time > now - day), [happenings, now])
  return (
    <Section title="The last 24 hours">
      <Load from={samples} waiting={<div className="plate h-[338px]" />}>
        {() => <DayPicture title={`Load of ${node?.hostName ?? 'the node'}`} unit={node ? `of ${count(node.cpuCount, 'core')}` : ''} points={points} events={events} now={now} />}
      </Load>
    </Section>
  )
}

/** An address or the name of a value, which somebody may copy. */
const literal = /(\b\d{1,3}(?:\.\d{1,3}){3}\b|\b[A-Z][A-Z0-9]*_[A-Z0-9_]+\b)/g

const WithLiterals = ({ text }: { text: string }) => <Literals small>{text.replace(literal, '`$1`')}</Literals>

function Changes({ known, happenings }: { known: ListHistoryResponse; happenings: Happening[] }) {
  if (known.entries.length === 0) return <p className="type-sentence text-bone-2">Nothing has happened yet.</p>
  return (
    <ul aria-label="What changed" data-rows>
      {happenings.map(({ key, time, clock, mark, title, by, link, undo }) => (
        <li key={key} className="border-rule-1 flex gap-x-0 border-b py-[11px] last:border-none">
          <time dateTime={new Date(time).toISOString()} title={when(timestampFromMs(time))} className="type-mono-small text-bone-3 w-[54px] flex-none leading-5">
            {clock}
          </time>
          <div className="min-w-0 flex-1">
            <p className="flex items-baseline gap-2">
              {mark && <Mark kind={mark} />}
              <Link {...link} className="target min-w-0 hover:underline hover:underline-offset-[3px]" title={title}>
                <span className="block truncate">
                  <WithLiterals text={title} />
                </span>
              </Link>
            </p>
            <Slot className="type-small text-bone-3 mt-px flex min-h-4 items-center [&_[data-receipt]]:min-h-4 [&_button]:relative [&_button]:min-h-4 [&_button]:text-[12px] [&_button]:leading-4 [&_button]:font-normal [&_button]:before:absolute [&_button]:before:-inset-x-2 [&_button]:before:-inset-y-3">
              <span className="min-w-0 truncate" title={by}>
                <WithLiterals text={by} />
              </span>
              {undo && (
                <>
                  <span aria-hidden="true" className="mx-1">
                    ·
                  </span>
                  <UndoButton run={undo} kind="link" />
                </>
              )}
            </Slot>
          </div>
        </li>
      ))}
    </ul>
  )
}
