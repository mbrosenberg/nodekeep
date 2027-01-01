import type { ReactNode } from 'react'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import type { GetNodeResponse } from '../gen/nodekeep/v1/node_pb'
import { ChangeButton } from '../ui/action'
import { bytes, count, when } from '../ui/format'
import { LiveLog } from '../ui/live-log'
import { EntryPage, Facts, Load } from '../ui/parts'
import { HealthNotes } from './health-notes'
import { MovedNote } from './moved-note'
import { RestartNode, RestartNote } from './restart-note'
import { PlaceRisk } from './severity'
import { Usage } from './usage'
import { useNode } from './use-node'

/** What all pages about the node have in common. */
export function NodeFrame({ tab, actions, children }: { tab: string; actions?: ReactNode; children: ReactNode }) {
  const { data: node } = useNode()
  return (
    <EntryPage entry="nodes" tab={tab} title={node?.hostName ?? 'Node'} text={node && [node.model, node.operatingSystem].filter(Boolean).join(', ')} actions={actions} about={{ kind: SubjectKind.NODE, name: '' }}>
      {children}
    </EntryPage>
  )
}

export function NodePage() {
  return (
    <NodeFrame
      tab="Overview"
      actions={
        <>
          <RestartNode />
          <ChangeButton word="Shut down" subject="the node" change={{ case: 'shutDownNode', value: {} }} />
        </>
      }
    >
      {/* Nobody tells when the temperature changes. */}
      <Load from={useNode(30)}>{(node) => <Overview node={node} />}</Load>
    </NodeFrame>
  )
}

function Overview({ node }: { node: GetNodeResponse }) {
  const celsius = node.temperatureCelsius
  // Not every node has a sensor.
  const temperature: [string, ReactNode][] = celsius === undefined ? [] : [['Temperature', `${Math.round(celsius)} °C`]]
  return (
    <>
      <MovedNote />
      <HealthNotes />
      <RestartNote />
      <Usage limit={node.memoryBytes} />
      <Facts
        facts={[
          ['Hardware', [node.architecture, count(node.cpuCount, 'core'), node.memoryBytes > 0n && bytes(node.memoryBytes)].filter(Boolean).join(', ')],
          ['Kernel', node.kernel],
          ...temperature,
          ['Address', node.network?.now ? `${node.network.now.address}, over ${node.network.interface}` : 'None'],
          ['Runs since', node.bootTime ? when(node.bootTime) : 'Unknown'],
          [
            'Vulnerabilities',
            <PlaceRisk key="vulnerabilities" name="the node" where="node" />,
          ],
        ]}
      />
    </>
  )
}

export function NodeLogPage() {
  return (
    <NodeFrame tab="Log">
      <LiveLog name="node" from={{ node: true }} />
    </NodeFrame>
  )
}
