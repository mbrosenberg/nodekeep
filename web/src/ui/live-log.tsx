import { useSearch } from '@tanstack/react-router'
import { useEffect, useState } from 'react'
import { api, follow, messageOf } from '../api'
import type { LogPast } from '../gen/nodekeep/v1/container_pb'
import { type LogFilter, logTimes, readLogFilter } from '../pages/log-filter'
import { ChoiceField, SearchField } from './form'
import { when } from './format'
import { Log, type LogLine } from './log'
import { useSettled } from './use-settled'
import { useShow } from './way-back'

/** How many of the last lines the page begins with. Whoever looks for something gets as many as it keeps. */
const tail = 500
const most = 5000

interface Source {
  containers?: string[]
  /** The log of the node itself, or that of one of its services. */
  node?: boolean
  service?: string
}

interface State {
  /** What the lines are the answer to. */
  request?: string
  lines: LogLine[]
  past?: LogPast
  /** Why there is no answer to a request. */
  problem?: { request: string; text: string }
}

/** Says which older lines are not here. */
function missingIn(past: LogPast | undefined, lines: number) {
  if (past?.more || lines === most) return 'There are older ones'
  return past?.readSince && `The log is so large that only its lines since ${when(past.readSince)} were searched`
}

/** What containers or services write, as they write it. */
export function LiveLog({ name, from }: { name: string; from: Source }) {
  const { text = '', problems, hours, container } = readLogFilter(useSearch({ strict: false }))
  const show = useShow<LogFilter>()
  const [state, setState] = useState<State>({ lines: [] })
  const wanted = useSettled(text.trim())
  const chosen = Boolean(wanted || problems || hours)
  const containers = from.containers ?? []
  // The address can be from before a container was removed.
  const only = container !== undefined && containers.includes(container) ? container : undefined
  const request = JSON.stringify({ ...from, ...(only ? { containers: [only] } : {}), text: wanted, problems, hours, tail: chosen ? most : tail })
  const named = (containers.length > 1 && !only) || (from.node && !from.service)
  useEffect(() => {
    const source = JSON.parse(request) as Source
    const abort = new AbortController()
    let count = 0
    const once = async () => {
      // A new connection begins with old lines again. Until all of them are here, the page shows those of before.
      let lines: LogLine[] = []
      let past: LogPast | undefined
      try {
        for await (const response of api.streamLogs(source, { signal: abort.signal })) {
          const added = response.entries.map((entry): LogLine => ({
            key: count++,
            time: entry.time,
            source: named ? entry.source : undefined,
            text: entry.text,
            level: entry.problem ? 'problem' : undefined,
          }))
          lines = [...lines, ...added].slice(-most)
          past = response.past ?? past
          if (past) setState({ request, lines, past })
        }
      } catch (error) {
        // Try again.
        if (!abort.signal.aborted) setState((state) => ({ ...state, problem: { request, text: messageOf(error) } }))
      }
      return past !== undefined
    }
    if (source.node || source.containers?.length) void follow(abort.signal, once)
    return () => abort.abort()
  }, [request, named])
  const empty = !from.node && !from.containers?.length
  const here = state.request === request && wanted === text.trim()
  const problem = state.problem?.request === request ? state.problem.text : undefined
  return (
    <Log
      name={name}
      lines={state.lines}
      live={!empty}
      problems={problems === true}
      onProblems={(problems) => show({ problems: problems || undefined })}
      waiting={empty ? 'There is no container' : here ? undefined : (problem ?? 'Searching')}
      missing={missingIn(state.past, state.lines.length)}
      fields={
        <div role="search" aria-label="Filter" className="flex flex-wrap items-center gap-2">
          <div className="min-w-56 flex-1 max-md:w-full max-md:flex-none">
            <SearchField title="Find in the log" value={text} onChange={(text) => show({ text: text || undefined })} />
          </div>
          {containers.length > 1 && (
            <div className="w-56 max-md:w-full">
              <ChoiceField title="Container" none="All containers" value={only} onChange={(container) => show({ container: container || undefined })} groups={[['', containers.map((name) => [name, name])]]} />
            </div>
          )}
          <div className="w-56 max-md:w-full">
            <ChoiceField title="Time" none="All the time" value={hours?.toString()} onChange={(hours) => show({ hours: hours ? Number(hours) : undefined })} groups={[['', logTimes.map(([hours, title]) => [String(hours), title])]]} />
          </div>
        </div>
      }
    />
  )
}
