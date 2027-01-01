import type { NodeService } from '../gen/nodekeep/v1/node_pb'
import { ChangeButton } from '../ui/action'
import { powerOfService } from './offers'

/** The buttons that start, stop, or restart a service of the node. Only is for a part of them. */
export function ServicePower({ service, only }: { service: NodeService; only?: 'start' | 'others' }) {
  return powerOfService(service)
    .filter(({ word }) => only === undefined || (word === 'Start') === (only === 'start'))
    .map(({ word, change }) => <ChangeButton key={word} word={word} subject={service.name} change={change} />)
}
