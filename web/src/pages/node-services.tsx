import { useSearch } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { type NodeService, type RemovedService, ServiceState } from '../gen/nodekeep/v1/node_pb'
import { Actions, ButtonLink, ChangeButton, Filters, Slot } from '../ui/action'
import { SearchField } from '../ui/form'
import { bytes, count, nearDay, onDay } from '../ui/format'
import { Icon } from '../ui/icons'
import { Literals } from '../ui/literals'
import { LiveState } from '../ui/live'
import { Mark } from '../ui/mark'
import { Facts, Load, Section, Status } from '../ui/parts'
import { type Column, Table } from '../ui/table'
import { FilterRow } from '../ui/table-parts'
import { Strong } from '../ui/strip'
import { useShow } from '../ui/way-back'
import { NodeFrame } from './node-frame'
import { powerOfService } from './offers'
import { isWanted, type ServiceFilter, serviceParts } from './service-filter'
import { ServiceLastLines } from './service-last-lines'
import { actionOf, adviceOf, byVerdict, canRemove, cvesText, portsText, reachOf, stateOfService, summaryOf, verdicts, whatListens, whatRemoveDoes, whoNeeds } from './service-texts'
import { useServices } from './use-node'

export function ServicesPage() {
  return (
    <NodeFrame tab="Services">
      <Load from={useServices()}>{({ services, removed }) => <Services services={services} removed={removed} />}</Load>
    </NodeFrame>
  )
}

const aboutOf = (name: string) => ({ kind: SubjectKind.SERVICE, name })

function Services({ services, removed }: { services: NodeService[]; removed: RemovedService[] }) {
  const { text = '', only }: ServiceFilter = useSearch({ from: '/nodes/services' })
  const show = useShow<ServiceFilter>()
  const found = services.filter((service) => isWanted(service, text))
  const part = serviceParts.find((part) => part.only === only) ?? serviceParts[0]
  const [summary, unneeded] = summaryOf(services)
  return (
    <>
      <p className="type-sentence text-bone-2 mt-2">
        {summary}
        {unneeded && (
          <>
            , <Strong>{unneeded}</Strong>
          </>
        )}
        .
      </p>
      <div className="flex flex-col gap-2">
        <FilterRow>
          <SearchField title="Find a service" value={text} onChange={(text) => show({ text: text || undefined })} />
          <Filters label="Show" filters={serviceParts.map(({ title, has }) => ({ title, count: found.filter(has).length }))} chosen={serviceParts.indexOf(part)} onChoose={(index) => show({ only: serviceParts[index]?.only })} />
        </FilterRow>
        <Table
          label="Services"
          columns={columns}
          rows={byVerdict(found.filter(part.has))}
          rowKey={({ name }) => name}
          empty={text ? 'No service has these words.' : only === 'unneeded' ? 'Nodekeep has found no service that nobody needs.' : 'No service is there.'}
          detail={{ of: (service) => <Analysis service={service} />, label: ({ name }) => name }}
        />
      </div>
      {removed.length > 0 && <Removed services={removed} />}
    </>
  )
}

const columns: Column<NodeService>[] = [
  {
    title: 'Service',
    width: 352,
    cell: ({ name, purpose, description }) => (
      <span className="relative block @min-[640px]:pl-6">
        <Icon name="cog" className="text-bone-3 absolute top-0.5 left-0 @max-[640px]:hidden" />
        <span className="type-mono text-bone-1 block text-[13.5px] font-medium wrap-anywhere">{name}</span>
        <span className="second-line">{purpose || description}</span>
      </span>
    ),
  },
  {
    title: 'State',
    stack: 'side',
    width: 184,
    cell: (service) => {
      const { mark, text, since } = stateOfService(service)
      return (
        <LiveState about={aboutOf(service.name)}>
          <Status mark={mark}>{text}</Status>
          {since && <span className="second-line @min-[640px]:pl-4 @max-[640px]:hidden">{since}</span>}
        </LiveState>
      )
    },
  },
  {
    title: 'Listens',
    rank: 2,
    width: 196,
    cell: ({ ports, portsUnknown }) =>
      ports.length === 0 ? (
        portsUnknown && <span className="text-bone-3">Unknown</span>
      ) : (
        <>
          <span className="type-mono text-bone-2">{portsText(ports)}</span>
          <span className="second-line">{reachOf(ports).short}</span>
        </>
      ),
  },
  {
    title: 'Verdict',
    stack: 'line',
    width: 268,
    cell: ({ verdict, reason }) => {
      const { title, mark } = verdicts[verdict]
      return (
        <span className="grid grid-cols-[8px_1fr] items-baseline gap-x-2">
          {mark ? <Mark kind={mark} /> : <span />}
          <span className={mark === 'better' ? 'font-medium' : mark ? 'text-bone-2' : 'text-bone-3'}>{title}</span>
          <span className="second-line col-start-2">{reason}</span>
        </span>
      )
    },
  },
  {
    title: '',
    width: 120,
    cell: (service) => {
      const action = actionOf(service)
      return <Actions about={aboutOf(service.name)}>{action && <ChangeButton word={action.word} subject={service.name} change={action.change} />}</Actions>
    },
  },
]

/** What a service is, who needs it, and what follows from that. */
function Analysis({ service }: { service: NodeService }) {
  const { name, about, description, memoryBytes, state, vulnerabilities = 0 } = service
  const action = actionOf(service)
  const others = powerOfService(service).filter(({ word }) => word !== action?.word)
  const facts: [string, ReactNode, ReactNode?][] = [
    ['What it is', about || `${description}. Nodekeep does not know this program.`],
    ['Who needs it', <Literals>{whoNeeds(service)}</Literals>],
    ['What listens', <Literals>{whatListens(service)}</Literals>],
  ]
  // A scan only knows packages.
  if (service.package) facts.push(['CVEs', <Literals>{cvesText(service)}</Literals>, vulnerabilities > 0 && <ButtonLink word="Show" label={`Show the CVEs of ${name}`} to="/nodes/security" />])
  if (memoryBytes > 0n) facts.push(['Memory', bytes(memoryBytes)])
  facts.push(['Advice', adviceOf(service)])
  if (canRemove(service)) facts.push(['What Remove does', <Literals>{whatRemoveDoes(service)}</Literals>])
  return (
    <div className="flex max-w-[784px] flex-col gap-4 [--label:136px] @min-[640px]:pl-6">
      {state === ServiceState.FAILED && (
        <div className="pt-4">
          <ServiceLastLines name={name} />
        </div>
      )}
      <Facts facts={facts} />
      <Slot about={aboutOf(name)} className="-ml-2 flex flex-wrap items-center gap-2">
        {others.map(({ word, change }) => (
          <ChangeButton key={word} word={word} subject={name} kind="plain" change={change} />
        ))}
        <span className="ml-2">
          <ButtonLink word="Show log" label={`Show the log of ${name}`} to="/nodes/log" search={{ service: name }} />
        </span>
      </Slot>
    </div>
  )
}

function Removed({ services }: { services: RemovedService[] }) {
  return (
    <Section title="Removed" note="Nodekeep can install these again">
      <Table
        label="Removed services"
        rows={services}
        rowKey={({ keptId }) => keptId}
        empty=""
        columns={[
          {
            title: 'Service',
            width: 352,
            cell: ({ name, purpose }) => (
              <>
                <span className="type-mono text-[13.5px] font-medium wrap-anywhere">{name}</span>
                <span className="second-line">{purpose}</span>
              </>
            ),
          },
          { title: 'Removed', width: 184, cell: ({ removedTime }) => <span className="text-bone-2">{removedTime && <><span className="@min-[640px]:hidden">removed </span>{onDay(removedTime)}</>}</span> },
          { title: 'Packages', rank: 2, width: 196, cell: ({ packages }) => <span className="text-bone-2">{count(packages.length, 'package')}</span> },
          { title: 'Kept until', width: 268, cell: ({ untilTime }) => <span className="text-bone-2">{untilTime && <><span className="@min-[640px]:hidden">kept until </span>{nearDay(untilTime)}</>}</span> },
          {
            title: '',
            width: 120,
            cell: ({ name, keptId }) => (
              <Actions about={aboutOf(name)}>
                <ChangeButton word="Restore" subject={name} change={{ case: 'restoreService', value: { keptId } }} />
              </Actions>
            ),
          },
        ]}
      />
    </Section>
  )
}
