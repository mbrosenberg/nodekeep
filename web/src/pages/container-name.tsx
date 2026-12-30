import { Link } from '@tanstack/react-router'
import type { Container } from '../gen/nodekeep/v1/workload_pb'
import { Status } from '../ui/parts'
import { stateOf } from './container-state'
import { NewerVersion } from './update'

/** A container with its image, and with the newer version if Nodekeep can install it. */
export function ContainerName({ container, managed }: { container: Container; managed?: boolean }) {
  return (
    <>
      <Link to="/containers/$name" params={{ name: container.name }} className="link">
        {container.name}
      </Link>
      <span className="text-muted block break-all">{container.image}</span>
      {managed && <NewerVersion container={container.name} />}
    </>
  )
}

export function ContainerStatus({ container }: { container: Container }) {
  const state = stateOf(container)
  return <Status tone={state.tone}>{state.text}</Status>
}
