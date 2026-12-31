import type { NodeService } from '../gen/nodekeep/v1/node_pb'
import { ChangeButton } from '../ui/action'
import { powerOfService } from './offers'

/** The buttons that start, stop, or restart a service of the node. */
export function ServicePower({ service, compact }: { service: NodeService; compact?: boolean }) {
  return powerOfService(service).map(({ word, change }) => <ChangeButton key={word} compact={compact} word={word} subject={service.name} change={change} />)
}
