import { Link } from '@tanstack/react-router'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { Container } from '../gen/nodekeep/v1/workload_pb'
import { LiveState } from '../ui/live'
import { LongName, Status } from '../ui/parts'
import { stateOf } from './container-state'

/** A container with its image. */
export function ContainerName({ container }: { container: Container }) {
  return (
    <>
      <Link to="/containers/$name" params={{ name: container.name }} className="link">
        {container.name}
      </Link>
      <LongName className="text-bone-3 block">{container.image}</LongName>
    </>
  )
}

/** workload is what the container belongs to, if that is anything. */
export function ContainerStatus({ container, workload }: { container: Container; workload?: string }) {
  const state = stateOf(container)
  return (
    <LiveState about={{ kind: SubjectKind.CONTAINER, name: container.name, workload }}>
      <Status mark={state.mark}>{state.text}</Status>
    </LiveState>
  )
}
