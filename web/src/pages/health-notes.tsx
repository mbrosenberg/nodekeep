import { HealthProblemKind as Kind } from '../gen/nodekeep/v1/node_pb'
import { useOverview } from '../areas/use-overview'
import { ButtonLink } from '../ui/action'
import { Note } from '../ui/parts'

/** What is about the node as a whole. A disk and a service say themselves what is wrong with them. */
const ofNode = [Kind.MEMORY, Kind.HEAT, Kind.POWER]

/** Says what the node itself lacks, while that is so. */
export function HealthNotes() {
  return useOverview()
    .data?.node?.problems.filter(({ kind }) => ofNode.includes(kind))
    .map(({ kind, title, text }) => (
      // Only somebody at the node can help with its power.
      <Note key={kind} inline mark="look" title={title} action={kind !== Kind.POWER && <ButtonLink word="Show" label="Show the apps" to="/apps" />}>
        {text}
      </Note>
    ))
}
