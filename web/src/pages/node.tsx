import { useSearch } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { useOverview } from '../areas/use-overview'
import { type GetNodeResponse, HealthProblemKind } from '../gen/nodekeep/v1/node_pb'
import { ButtonLink } from '../ui/action'
import { bytes, count, when } from '../ui/format'
import { LiveLog } from '../ui/live-log'
import { Facts, Line, Load, Section, Status } from '../ui/parts'
import { FilterRow } from '../ui/table-parts'
import type { NodeLogFilter } from './log-filter'
import { bitsOf, builtIn, hardwareOf, systemOf } from './node-facts'
import { NodeFrame } from './node-frame'
import { NodeLoad } from './node-load'
import { useMessages } from './use-messages'
import { useNode } from './use-node'

export function NodePage() {
  return (
    <NodeFrame tab="Overview">
      <Load from={useNode()}>
        {(node) => (
          <>
            <NodeLoad node={node} />
            <Machine node={node} />
          </>
        )}
      </Load>
    </NodeFrame>
  )
}

function Machine({ node }: { node: GetNodeResponse }) {
  const { model, cpuCount, memoryBytes, operatingSystem, architecture, kernel, bootTime, watchesPower } = node
  const facts: [string, ReactNode, ReactNode?][] = [
    ['Hardware', [hardwareOf(model), count(cpuCount, 'core'), memoryBytes > 0n && bytes(builtIn(memoryBytes))].filter(Boolean).join(', ')],
    ['System', [systemOf(operatingSystem), bitsOf(architecture)].filter(Boolean).join(', ')],
    ['Kernel', <span className="type-mono wrap-anywhere">{kernel}</span>],
    ['Runs since', bootTime ? when(bootTime) : 'Unknown'],
  ]
  // Only some computers notice that.
  if (watchesPower) facts.push(['Power', <Power />])
  facts.push(['Sign of life', <SignOfLife />, <ButtonLink word="Show" label="Show the sign of life in the settings" to="/settings/messages" />])
  return (
    <Section title="Machine">
      <Facts facts={facts} />
    </Section>
  )
}

function Power() {
  const problems = useOverview().data?.node?.problems
  if (!problems) return '…'
  return problems.some(({ kind }) => kind === HealthProblemKind.POWER) ? <Line mark="look">The power supply is too weak</Line> : 'The power supply is strong enough'
}

/** Whether somebody hears of it if the whole node is down. */
function SignOfLife() {
  const { data } = useMessages()
  if (!data) return '…'
  if (!data.settings?.signOfLifeAddress) return <span className="text-bone-2">Off. Nobody tells you if the node is down.</span>
  if (data.signOfLifeProblem) return <Status mark="look">Does not work</Status>
  return 'Calls an address every 5 minutes'
}

export function NodeLogPage() {
  const { service }: NodeLogFilter = useSearch({ from: '/nodes/log' })
  return (
    <NodeFrame tab="Log">
      {service && (
        <FilterRow
          text={
            <>
              Only what <span className="type-mono text-bone-1">{service}</span> writes.
            </>
          }
        >
          <ButtonLink word="Show all" label="Show the log of the whole node" to="/nodes/log" />
        </FilterRow>
      )}
      <LiveLog key={service} name={service ?? 'node'} from={{ node: true, service }} />
    </NodeFrame>
  )
}
