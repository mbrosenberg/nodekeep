import { useCallback, useSyncExternalStore } from 'react'
import { api, follow, isFinal, queries } from './api'
import { type CrashReport, LogLevel, type Run, type RunLogLine, RunStatus } from './gen/nodekeep/v1/change_pb'
import type { LogLine } from './ui/log'

/** A container that did not start, with its last lines. */
export interface Crash {
  report: CrashReport
  lines: LogLine[]
}

/** What is known about a run that somebody follows. */
export interface Watched {
  run?: Run
  lines: LogLine[]
  crashes: Crash[]
  /** Why nothing is known, or not any more. */
  error?: unknown
  /** Whether the run goes on, but the node does not answer. */
  lost: boolean
}

const nothing: Watched = { lines: [], crashes: [], lost: false }

const levels: Partial<Record<LogLevel, LogLine['level']>> = { [LogLevel.WARNING]: 'warning', [LogLevel.ERROR]: 'problem' }

const linesOf = (lines: RunLogLine[], first = 0) => lines.map((line, index): LogLine => ({ key: first + index, time: line.time, text: line.text, level: levels[line.level] }))

/** The key of what a run has made, among the loaded data. */
export const resultKey = (run?: string) => ['run-result', run]

interface Watch {
  state: Watched
  listeners: Set<() => void>
  abort: AbortController
}

/** Everybody who follows the same run shares one connection, because a browser has only few of them. */
const watches = new Map<string, Watch>()

/** Follows a run until its end, also after the connection was lost. */
function begin(id: string): Watch {
  const watch: Watch = { state: nothing, listeners: new Set(), abort: new AbortController() }
  const { signal } = watch.abort
  const set = (state: Watched) => {
    watch.state = state
    for (const listener of [...watch.listeners]) listener()
  }
  // The server can restart, as a part of this very run. Then the page asks again.
  void follow(signal, async () => {
    let { run }: Watched = nothing
    let { lines, crashes }: Watched = nothing
    try {
      for await (const response of api.streamRun({ runId: id }, { signal })) {
        run = response.run ?? run
        lines = [...lines, ...linesOf(response.lines, lines.length)]
        if (response.crashes.length > 0) crashes = response.crashes.map((report) => ({ report, lines: linesOf(report.lines) }))
        if (signal.aborted) break
        // A run can replace its result, such as a link that is too old.
        if (run?.hasResult) void queries.invalidateQueries({ queryKey: resultKey(id) })
        set({ run, lines, crashes, lost: false })
      }
    } catch (error) {
      if (signal.aborted) return false
      // The end of an older connection says nothing about the run.
      set({ ...watch.state, error, lost: !isFinal(error) })
      if (isFinal(error)) watch.abort.abort()
    }
    if (run && run.status !== RunStatus.RUNNING) watch.abort.abort()
    return run !== undefined
  })
  return watch
}

/** Follows a run until the returned function is called. */
function watchRun(id: string, listener: () => void) {
  const watch = watches.get(id) ?? begin(id)
  watches.set(id, watch)
  watch.listeners.add(listener)
  return () => {
    watch.listeners.delete(listener)
    if (watch.listeners.size > 0 || watches.get(id) !== watch) return
    watch.abort.abort()
    watches.delete(id)
  }
}

/** What a run does now, and what it has written. */
export function useWatchedRun(id: string) {
  const watch = useCallback((listener: () => void) => watchRun(id, listener), [id])
  return useSyncExternalStore(watch, () => watches.get(id)?.state ?? nothing)
}

/**
 * Waits until a run has ended or enough has happened, also over a lost connection. Some steps only
 * begin while somebody follows the run, because they can cut the connection.
 */
export function waitFor(id: string, enough: (run: Run) => boolean = () => false) {
  return new Promise<Run>((resolve, reject) => {
    const look = () => {
      const { run, error } = watches.get(id)?.state ?? nothing
      const isOver = run && (run.status !== RunStatus.RUNNING || enough(run))
      if (!isOver && !(error && isFinal(error))) return
      // The listener is only there after the call that adds it.
      queueMicrotask(() => stop())
      if (isOver) resolve(run)
      else reject(error)
    }
    const stop = watchRun(id, look)
    look()
  })
}
