import { Link } from '@tanstack/react-router'
import type { Container } from '../gen/nodekeep/v1/workload_pb'
import { Status } from '../ui/parts'
import { stateOf } from './container-state'
import { NewerVersion } from './update'

/** What every table of containers begins with. */
export const containerColumns = [
  {
    title: 'Container',
    cell: (container: Container) => (
      <>
        <Link to="/containers/$name" params={{ name: container.name }} className="link">
          {container.name}
        </Link>
        <span className="text-muted block break-all">{container.image}</span>
        <NewerVersion container={container.name} />
      </>
    ),
  },
  { title: 'State', cell: (container: Container) => <Status tone={stateOf(container).tone}>{stateOf(container).text}</Status> },
]
