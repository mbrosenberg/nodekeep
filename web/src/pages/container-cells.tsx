import type { Container } from '../gen/nodekeep/v1/workload_pb'
import { type About, useRunAbout } from '../runs'
import { LiveState } from '../ui/live'
import type { MarkKind } from '../ui/mark'
import { LongName, Status } from '../ui/parts'
import { NameLink } from '../ui/table-parts'
import { runsFor } from './app-row'
import { SeverityBar } from './severity'
import { totalOf } from './severity-names'
import { NewestVersion } from './update'
import { repositoryOf, tagOf } from './versions'
import { useTargetsOf } from './vulnerabilities'

/** The name of a container and its image. It leads to its page. */
export const ContainerName = ({ container: { name, image } }: { container: Container }) => (
  <>
    <NameLink to="/containers/$name" params={{ name }}>
      {name}
    </NameLink>
    <LongName className="text-bone-3 mt-px block">{repositoryOf(image)}</LongName>
  </>
)

interface StateCellProps {
  about: About
  state: { mark: MarkKind; text: string }
  containers: Container[]
  /** Why it does not work, if Nodekeep knows that. */
  problem?: string
}

/** How one or several containers are, and for how long they have run. */
export function StateCell({ about, state: { mark, text }, containers, problem }: StateCellProps) {
  const time = mark === 'good' && runsFor(containers)
  return (
    <LiveState about={about}>
      <Status mark={mark}>{mark === 'good' ? 'Runs' : text}</Status>
      {(problem || time) && <span className={`second-line @min-[640px]:pl-4 ${problem ? '' : '@max-[640px]:hidden'}`}>{problem || `for ${time}`}</span>}
    </LiveState>
  )
}

interface VersionCellProps {
  container: Container
  workload: string
  about: About
  /** The next version of a database, such as "PostgreSQL 19". Its data has to move for it. */
  newer?: string
}

/** Which version a container has, and which one it can have. */
export function VersionCell({ container: { name, image }, workload, about, newer }: VersionCellProps) {
  const run = useRunAbout(about)
  const tag = tagOf(image)
  const change = run?.differences.find(({ before, after }) => after && (before === tag || after === tag))
  if (change) {
    return (
      <span className="type-mono text-bone-2">
        {change.before} → {change.after}
      </span>
    )
  }
  return (
    <>
      <span className="type-mono break-words">{tag}</span>
      <span className="type-small text-bone-3 mt-0.5 block empty:hidden">
        <NewestVersion brief workload={workload} container={name} newer={newer} />
      </span>
    </>
  )
}

/** What a scan has found in the image of a container. */
export function CvesCell({ container }: { container: Container }) {
  const [target] = useTargetsOf([container.name])
  if (!target?.scanTime) return <span className="text-bone-3">Not scanned</span>
  if (totalOf(target) > 0) return <SeverityBar numbers={target} />
  return (
    <span className="text-bone-3">
      <span className="@max-[640px]:hidden">None</span>
      <span className="@min-[640px]:hidden">No CVE</span>
    </span>
  )
}
