import { Link, useParams, useSearch } from '@tanstack/react-router'
import { type NodeService, ServiceState } from '../gen/nodekeep/v1/node_pb'
import { Actions, ChangeButton } from '../ui/action'
import { SearchField } from '../ui/form'
import { bytes, count, when } from '../ui/format'
import { LiveLog } from '../ui/live-log'
import { Load, Page, Section, Status, Table } from '../ui/parts'
import type { Tone } from '../ui/tone'
import { useShow } from '../ui/way-back'
import { NodeFrame } from './node'
import { powerOfService } from './offers'
import { useServices } from './use-node'

const states: Record<ServiceState, { tone: Tone; text: string }> = {
  [ServiceState.UNSPECIFIED]: { tone: 'muted', text: 'Unknown' },
  [ServiceState.RUNNING]: { tone: 'good', text: 'Runs' },
  [ServiceState.STOPPED]: { tone: 'muted', text: 'Stopped' },
  [ServiceState.STARTING]: { tone: 'running', text: 'Starting' },
  [ServiceState.FAILED]: { tone: 'critical', text: 'Failed' },
}

function ServiceStateOf({ service }: { service: NodeService }) {
  const { tone, text } = states[service.state]
  return <Status tone={tone}>{text}</Status>
}

function ServicePower({ service, compact }: { service: NodeService; compact?: boolean }) {
  return powerOfService(service).map(({ word, change }) => <ChangeButton key={word} compact={compact} word={word} subject={service.name} change={change} />)
}

export function ServicesPage() {
  const { text = '' } = useSearch({ from: '/nodes/services' })
  const show = useShow<{ text: string }>()
  const wanted = text.toLowerCase()
  return (
    <NodeFrame>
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
                      <span className="text-muted block font-sans">{service.description}</span>
                    </>
                  ),
                },
                { title: 'State', cell: (service) => <ServiceStateOf service={service} /> },
                { title: 'Memory', wide: true, cell: (service) => service.memoryBytes > 0n && <span className="whitespace-nowrap">{bytes(service.memoryBytes)}</span> },
                { title: 'Since', wide: true, cell: (service) => service.since && <span className="whitespace-nowrap">{when(service.since)}</span> },
                {
                  title: '',
                  cell: (service) => (
                    <Actions>
                      <ServicePower compact service={service} />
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
      path={[{ title: 'Services', link: { to: '/nodes/services' } }]}
      status={service && <ServiceStateOf service={service} />}
      actions={service && <ServicePower service={service} />}
    >
      <LiveLog name={name} from={{ node: true, service: name }} />
    </Page>
  )
}
