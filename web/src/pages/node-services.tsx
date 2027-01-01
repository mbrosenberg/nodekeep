import { Link, useParams, useSearch } from '@tanstack/react-router'
import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { type NodeService, ServiceState } from '../gen/nodekeep/v1/node_pb'
import { Actions } from '../ui/action'
import { SearchField } from '../ui/form'
import { bytes, count, when } from '../ui/format'
import { LiveLog } from '../ui/live-log'
import { LiveState } from '../ui/live'
import { Load, Page, Section, Status } from '../ui/parts'
import { Table } from '../ui/table'
import type { MarkKind } from '../ui/mark'
import { useShow } from '../ui/way-back'
import { NodeFrame } from './node'
import { ServicePower } from './service-power'
import { useServices } from './use-node'

const states: Record<ServiceState, { mark: MarkKind; text: string }> = {
  [ServiceState.UNSPECIFIED]: { mark: 'none', text: 'Unknown' },
  [ServiceState.RUNNING]: { mark: 'good', text: 'Runs' },
  [ServiceState.STOPPED]: { mark: 'off', text: 'Stopped' },
  [ServiceState.STARTING]: { mark: 'running', text: 'Starting' },
  [ServiceState.FAILED]: { mark: 'wrong', text: 'Failed' },
}

function ServiceStateOf({ service }: { service: NodeService }) {
  const { mark, text } = states[service.state]
  return <Status mark={mark}>{text}</Status>
}

export function ServicesPage() {
  const { text = '' } = useSearch({ from: '/nodes/services' })
  const show = useShow<{ text: string }>()
  const wanted = text.toLowerCase()
  return (
    <NodeFrame tab="Services">
      <Load from={useServices()}>
        {({ services }) => (
          <Section
            title={count(services.filter((service) => service.state === ServiceState.RUNNING).length, 'service runs', 'services run')}
            note="Those of Debian. Containers have their own pages"
            actions={<SearchField title="Find a service" value={text} onChange={(text) => show({ text: text || undefined })} />}
          >
            <Table
              label="Services"
              rows={services.filter((service) => `${service.name} ${service.description}`.toLowerCase().includes(wanted))}
              rowKey={(service) => service.name}
              empty="No service has this name."
              columns={[
                {
                  title: 'Service',
                  cell: (service) => (
                    <>
                      <Link to="/nodes/services/$name" params={{ name: service.name }} className="break-all hover:underline">
                        {service.name}
                      </Link>
                      <span className="second-line">{service.description}</span>
                    </>
                  ),
                },
                { title: 'State', stack: 'side', cell: (service) => <LiveState about={{ kind: SubjectKind.SERVICE, name: service.name }}><ServiceStateOf service={service} /></LiveState> },
                { title: 'Memory', rank: 3, cell: (service) => service.memoryBytes > 0n && <span className="whitespace-nowrap">{bytes(service.memoryBytes)}</span> },
                { title: 'Since', rank: 3, cell: (service) => service.since && <span className="whitespace-nowrap">{when(service.since)}</span> },
                {
                  title: '',
                  cell: (service) => (
                    <Actions about={{ kind: SubjectKind.SERVICE, name: service.name }} of={service.name} more={<ServicePower service={service} only="others" />}>
                      <ServicePower service={service} only="start" />
                    </Actions>
                  ),
                },
              ]}
            />
          </Section>
        )}
      </Load>
    </NodeFrame>
  )
}

export function ServicePage() {
  const { name } = useParams({ from: '/nodes/services/$name' })
  const service = useServices().data?.services.find((service) => service.name === name)
  return (
    <Page
      title={name}
      text={service?.description}
      path={[
        { title: 'Nodes', link: { to: '/nodes' } },
        { title: 'Services', link: { to: '/nodes/services' } },
      ]}
      about={{ kind: SubjectKind.SERVICE, name: name }}
      status={service && <ServiceStateOf service={service} />}
      actions={service && <ServicePower service={service} />}
    >
      <LiveLog name={name} from={{ node: true, service: name }} />
    </Page>
  )
}
