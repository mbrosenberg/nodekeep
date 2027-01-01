import type { NodeService } from '../gen/nodekeep/v1/node_pb'
import { ChangeButton } from '../ui/action'
import { neededOfService, type Part, partOf, powerOfService } from './offers'

/** The buttons that start, stop, or restart a service of the node. */
export function ServicePower({ service, part }: { service: NodeService; part?: Part }) {
  return partOf(powerOfService(service), part, neededOfService(service)).map(({ word, change }) => <ChangeButton key={word} word={word} subject={service.name} change={change} />)
}
