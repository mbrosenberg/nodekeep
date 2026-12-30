import type { ReactNode } from 'react'
import type { GetNodeResponse } from '../gen/nodekeep/v1/node_pb'
import { ChangeButton } from '../ui/action'
import { bytes, count, when } from '../ui/format'
import { LiveLog } from '../ui/live-log'
import { Facts, Load, Page, Tabs } from '../ui/parts'
import { sections } from '../ui/sections'
import { RestartNode, RestartNote } from './restart-note'
import { PlaceRisk } from './severity'
import { Usage } from './usage'
import { useNode } from './use-node'

/** What all pages about the node have in common. */
export function NodeFrame({ actions, children }: { actions?: ReactNode; children: ReactNode }) {
  const { data: node } = useNode()
  return (
    <Page title={node?.hostName ?? 'Node'} text={node && [node.model, node.operatingSystem].filter(Boolean).join(', ')} actions={actions}>
      <Tabs label="Node" tabs={sections.nodes.tabs} />
      {children}
    </Page>
  )
}

export function NodePage() {
  return (
    <NodeFrame
      actions={
        <>
          <ChangeButton word="Scan" subject="the node" change={{ case: 'scan', value: { targets: ['@node'] } }} />
          <RestartNode />
          <ChangeButton word="Shut down" subject="the node" change={{ case: 'shutDownNode', value: {} }} />
        </>
      }
    >
      <Load from={useNode()}>{(node) => <Overview node={node} />}</Load>
    </NodeFrame>
  )
}

function Overview({ node }: { node: GetNodeResponse }) {
  return (
    <>
      <RestartNote />
      <Usage limit={node.memoryBytes} />
      <Facts
        facts={[
          ['Hardware', [node.architecture, count(node.cpuCount, 'core'), node.memoryBytes > 0n && bytes(node.memoryBytes)].filter(Boolean).join(', ')],
          ['Kernel', node.kernel],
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
    <NodeFrame>
      <LiveLog name="node" from={{ node: true }} />
    </NodeFrame>
  )
}
