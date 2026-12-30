import type { Container } from '../gen/nodekeep/v1/workload_pb'
import { ChangeButton } from '../ui/action'
import { runs } from './container-state'

interface PowerProps {
  /** What it is about, as the user knows it. */
  subject: string
  workload: string
  containers: Container[]
  /** Whether it is about one container, and not about the whole workload. */
  single?: boolean
  canStop: boolean
  compact?: boolean
  /** Whether it can start although its containers are gone. */
  gone?: boolean
}

/** The buttons that restart, stop, and start a workload or one of its containers. */
export function Power({ subject, workload, containers, single, canStop, compact, gone }: PowerProps) {
  const target = { workload, container: single ? (containers[0]?.name ?? '') : '' }
  const running = containers.some(runs)
  return (
    <>
      {running && <ChangeButton compact={compact} word="Restart" subject={subject} change={{ case: 'restart', value: target }} />}
      {running && canStop && <ChangeButton compact={compact} word="Stop" subject={subject} change={{ case: 'stop', value: target }} />}
      {(!containers.every(runs) || (gone && containers.length === 0)) && <ChangeButton compact={compact} word="Start" subject={subject} change={{ case: 'start', value: target }} />}
    </>
  )
}
