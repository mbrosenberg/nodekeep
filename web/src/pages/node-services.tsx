import { Link, useNavigate, useParams, useSearch } from '@tanstack/react-router'
import { api, Topic, useCall } from '../api'
import { type NodeService, ServiceAction, ServiceState } from '../gen/nodekeep/v1/node_pb'
import { Actions, ChangeButton } from '../ui/action'
import { SearchField } from '../ui/form'
import { bytes, count, when } from '../ui/format'
import { LiveLog } from '../ui/live-log'
import { Load, Page, Section, Status, Table } from '../ui/parts'
import type { Tone } from '../ui/tone'
import { NodeFrame } from './node'

const states: Record<ServiceState, { tone: Tone; text: string }> = {
  [ServiceState.UNSPECIFIED]: { tone: 'muted', text: 'Unknown' },
  [ServiceState.RUNNING]: { tone: 'good', text: 'Runs' },
  [ServiceState.STOPPED]: { tone: 'muted', text: 'Stopped' },
  [ServiceState.STARTING]: { tone: 'running', text: 'Starting' },
  [ServiceState.FAILED]: { tone: 'critical', text: 'Failed' },
}

const useServices = () => useCall(['services'], (signal) => api.listServices({}, { signal }), { topics: [Topic.NODE], every: 30 })

function ServiceStateOf({ service }: { service: NodeService }) {
  const { tone, text } = states[service.state]
  return <Status tone={tone}>{text}</Status>
}

function ServicePower({ service, compact }: { service: NodeService; compact?: boolean }) {
  const button = (word: 'Start' | 'Stop' | 'Restart', action: ServiceAction) => <ChangeButton compact={compact} word={word} subject={service.name} change={{ case: 'controlService', value: { name: service.name, action } }} />
  if (service.state === ServiceState.STOPPED) return button('Start', ServiceAction.START)
  return (
    <>
      {service.canRestart && button('Restart', ServiceAction.RESTART)}
      {service.canStop && button('Stop', ServiceAction.STOP)}
    </>
  )
}

export function ServicesPage() {
  const { text = '' } = useSearch({ from: '/nodes/services' })
  const navigate = useNavigate()
  const wanted = text.toLowerCase()
  return (
    <NodeFrame>
      <Load from={useServices()}>
        {({ services }) => (
          <Section
            title={count(services.filter((service) => service.state === ServiceState.RUNNING).length, 'service runs', 'services run')}
            note="Those of Debian. Containers have their own pages"
            actions={<SearchField title="Find a service" value={text} onChange={(text) => void navigate({ to: '.', search: { text: text || undefined }, replace: true })} />}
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
