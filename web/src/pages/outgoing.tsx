import type { FormEvent } from 'react'
import type { App } from '../gen/nodekeep/v1/app_pb'
import { type GetOutgoingResponse, type OutgoingConnection, OutgoingMode } from '../gen/nodekeep/v1/firewall_pb'
import { Actions, Button, ButtonLink, ChangeButton } from '../ui/action'
import { useDraft } from '../ui/draft'
import { Choice, Fields, LinesField } from '../ui/form'
import { when } from '../ui/format'
import { Load, LongName, Note, Section, Status } from '../ui/parts'
import { Table } from '../ui/table'
import { usePropose } from '../ui/propose'
import { destinationsIn, destinationsOf, linesFrom, linesOf, portOf, titleOf } from './destinations'
import { useOutgoing } from './use-outgoing'

/** Where an app connects to, and what it may connect to. */
export function OutgoingConnections({ app }: { app: App }) {
  const outgoing = useOutgoing(app.name)
  return (
    <Load from={outgoing}>
      {(data) => (
        <>
          {/* After a change, the form begins with what is saved. */}
          <Limit key={JSON.stringify([app.name, data.outgoing?.mode, linesOf(data.outgoing?.destinations ?? [])])} app={app} data={data} />
          {(data.firewallOn || data.connections.length > 0) && <Connections app={app} data={data} />}
        </>
      )}
    </Load>
  )
}

/** Says why a limit does not hold. */
function WithoutLimit({ app, data }: { app: App; data: GetOutgoingResponse }) {
  return (
    <>
      {!data.firewallOn && (
        <Note title="The firewall is off" action={<ChangeButton word="Turn on" subject="the firewall" change={{ case: 'setFirewall', value: { on: true } }} />}>
          Without it, {app.title} connects to everything, and Nodekeep does not notice where.
        </Note>
      )}
      {data.freeContainers.length > 0 && (
        <Note
          mark="look"
          title={`No limit holds for ${data.freeContainers.join(', ')}`}
          action={<ButtonLink word="Change" label={`Change the compose.yaml of ${app.title}`} to="/apps/$name/compose" params={{ name: app.name }} />}
        >
          It has no network of its own. Without network_mode, it gets one.
        </Note>
      )}
    </>
  )
}

const modes = [
  { value: String(OutgoingMode.EVERYTHING), title: 'Everything', text: 'No limit.' },
  { value: String(OutgoingMode.ONLY), title: 'Only these', text: 'What you enter below. Nodekeep refuses everything else.' },
  { value: String(OutgoingMode.NOTHING), title: 'Nothing outside', text: 'For apps that need neither the internet nor other devices.' },
]

function Limit({ app, data }: { app: App; data: GetOutgoingResponse }) {
  const { outgoing, connections } = data
  const saved = outgoing?.mode ?? OutgoingMode.EVERYTHING
  const start = { mode: saved, text: linesOf(outgoing?.destinations ?? []) }
  const { draft, change, savedBy } = useDraft('outgoing', start)
  const propose = usePropose(undefined, savedBy)
  const only = draft.mode === OutgoingMode.ONLY
  const choose = (mode: OutgoingMode) => {
    change({ mode })
    // Whoever limits an app for the first time begins with what it has needed so far.
    if (mode === OutgoingMode.ONLY && draft.text === '') change({ text: linesFrom(connections) })
  }
  const save = (event: FormEvent) => {
    event.preventDefault()
    propose.mutate({ case: 'setOutgoing', value: { app: app.name, outgoing: { mode: draft.mode, destinations: only ? destinationsIn(draft.text) : [] } } })
  }
  return (
    <Section title="May connect to" note="Its own containers, its address and its sign-in always work">
      <WithoutLimit app={app} data={data} />
      <form onSubmit={save} className="flex flex-col gap-3">
        <Choice label="May connect to" options={modes} value={String(draft.mode)} onChange={(mode) => choose(Number(mode))} />
        {only && (
          <Fields>
            <LinesField
              title="Destinations"
              value={draft.text}
              onChange={(text) => change({ text })}
              placeholder="api.example.com 443"
              hint="One on each line: a name, an address or a network, then the ports if you want. *.example.com stands for all names below it."
            />
          </Fields>
        )}
        {(draft.mode !== saved || (only && draft.text !== start.text)) && (
          <div className="flex gap-2">
            <Button word="Save" submit disabled={only && draft.text.trim() === ''} busy={propose.isPending} />
          </div>
        )}
      </form>
    </Section>
  )
}

function StateOf({ connection: { allowed, refused }, on }: { connection: OutgoingConnection; on: boolean }) {
  if (allowed) return <Status mark="good">allowed</Status>
  if (!on) return <Status mark="look">open</Status>
  return refused > 0n ? <Status mark="wrong">refused</Status> : <Status mark="off">closed</Status>
}

function Connections({ app, data: { outgoing, connections, firewallOn } }: { app: App; data: GetOutgoingResponse }) {
  const allow = (connection: OutgoingConnection) => ({
    app: app.name,
    outgoing: { mode: OutgoingMode.ONLY, destinations: [...(outgoing?.destinations ?? []), ...destinationsOf(connection)] },
  })
  return (
    <Section title="Connections" note="Within the last 30 days">
      <Table<OutgoingConnection>
        label="Connections"
        rows={connections}
        rowKey={(connection) => `${titleOf(connection)} ${portOf(connection)}`}
        empty={`${app.title} has connected to nothing outside.`}
        columns={[
          {
            title: 'To',
            cell: (connection) => (
              <>
                <LongName>{titleOf(connection)}</LongName>
                {connection.names.length > 0 && <span className="text-bone-3 block break-all">{connection.address}</span>}
              </>
            ),
          },
          { title: 'Port', cell: portOf },
          { title: 'State', stack: 'side', cell: (connection) => <StateOf connection={connection} on={firewallOn} /> },
          { title: 'Connections', rank: 3, cell: ({ connections }) => String(connections) },
          { title: 'Refused', rank: 3, cell: ({ refused }) => String(refused) },
          { title: 'Last', cell: ({ lastTime }) => lastTime && when(lastTime) },
          {
            title: '',
            cell: (connection) =>
              !connection.allowed &&
              connection.port > 0 && (
                <Actions>
                  <ChangeButton word="Allow" subject={`${titleOf(connection)} ${portOf(connection)}`} change={{ case: 'setOutgoing', value: allow(connection) }} />
                </Actions>
              ),
          },
        ]}
      />
    </Section>
  )
}
