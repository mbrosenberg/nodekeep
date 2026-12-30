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
  /** Only the button that somebody needs first, or only the others. */
  part?: 'first' | 'others'
}

/** The buttons that start, restart, and stop a workload or one of its containers. */
export function Power({ subject, workload, containers, single, canStop, compact, part }: PowerProps) {
  const value = { workload, container: single ? (containers[0]?.name ?? '') : '' }
  const props = { subject, compact }
  const running = containers.some(runs)
  // Others can have stopped because they have done their job.
  const failed = containers.some(({ failed }) => failed)
  const start = !containers.every(runs) && <ChangeButton key="start" word="Start" change={{ case: 'start', value }} {...props} />
  const buttons = [
    failed && start,
    running && <ChangeButton key="restart" word="Restart" change={{ case: 'restart', value }} {...props} />,
    running && canStop && <ChangeButton key="stop" word="Stop" change={{ case: 'stop', value }} {...props} />,
    !failed && start,
  ].filter(Boolean)
  return part === 'first' ? buttons[0] : part === 'others' ? buttons.slice(1) : buttons
}
