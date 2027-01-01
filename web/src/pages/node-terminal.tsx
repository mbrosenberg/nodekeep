import { durationMs, timestampMs } from '@bufbuild/protobuf/wkt'
import { useParams } from '@tanstack/react-router'
import { lazy, type ReactNode, Suspense } from 'react'
import type { GetNodeTerminalResponse, Recording } from '../gen/nodekeep/v1/terminal_pb'
import { Actions, Button, ButtonLink } from '../ui/action'
import { count, roughly, when } from '../ui/format'
import { LazyTerminal } from '../ui/lazy-terminal'
import { Empty, Item, Load, Waiting, Section, Status } from '../ui/parts'
import { Table } from '../ui/table'
import { withScreenFont } from '../ui/screen-font'
import { useNow } from '../ui/use-now'
import { NodeFrame } from './node-frame'
import { Length } from './recording-length'
import { type Switch, useNodeTerminal, useTerminalSwitch } from './use-node-terminal'

export function NodeTerminalPage() {
  const change = useTerminalSwitch()
  const button = (word: Switch) => <Button word={word} disabled={change.isPending} onClick={() => change.mutate(word)} />
  return (
    <NodeFrame tab="Terminal">
      <Load from={useNodeTerminal()}>
        {(terminal) => (
          <>
            {terminal.endTime ? (
              <On terminal={terminal} end={timestampMs(terminal.endTime)} button={button('Turn off')}>
                {change.isPending ? <Waiting /> : <Item title="No shell is open" action={button('Open terminal')}>It ends with “exit”, or when no page has shown it for half a minute.</Item>}
              </On>
            ) : (
              <Off terminal={terminal} button={button('Turn on')} />
            )}
            <Recordings recordings={terminal.recordings} />
          </>
        )}
      </Load>
    </NodeFrame>
  )
}

function Off({ terminal: { blocked, lifetime }, button }: { terminal: GetNodeTerminalResponse; button: ReactNode }) {
  if (blocked) return <Empty>{blocked}</Empty>
  return (
    <Item title="The terminal is off" action={button}>
      It makes you root on this node for {lifetime && roughly(durationMs(lifetime))}. You can change and delete everything there, also Nodekeep itself, and nothing takes that back. It turns off earlier if you sign out, or if Nodekeep restarts. Keep the page open: half a minute after you leave it, the shell ends with everything that runs in it. What it shows is recorded.
    </Item>
  )
}

/** children stands in the place of the shell while there is none. */
function On({ terminal: { person, own, blocked, runId }, end, button, children }: { terminal: GetNodeTerminalResponse; end: number; button: ReactNode; children: ReactNode }) {
  return (
    <section aria-label="Terminal" className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-x-5 gap-y-2">
        <Status mark="look">
          <span className="text-bone-1">
            On{!own && ` for ${person}`}, <Left end={end} />
          </span>
        </Status>
        <span className="text-bone-3 min-w-0 flex-1 basis-60">Everything is recorded. Only administrators at home or in the VPN.{runId && !blocked && ' Half a minute after you leave this page, all that runs here ends.'}</span>
        {button}
      </div>
      {blocked ? <Empty>{blocked}</Empty> : own && (runId ? <LazyTerminal run={runId} /> : children)}
    </section>
  )
}

/** A component of its own, because it changes each second. */
function Left({ end }: { end: number }) {
  return `ends in ${roughly(end - useNow())}`
}

function Recordings({ recordings }: { recordings: Recording[] }) {
  return (
    <Section title="Recordings" note="Kept for one year">
      <Table
        label="Recordings"
        compact
        rows={recordings}
        rowKey={({ runId }) => runId}
        empty="Nobody has opened the terminal yet."
        columns={[
          { title: 'When', cell: ({ startTime }) => startTime && when(startTime) },
          { title: 'Who', cell: ({ person }) => person },
          { title: 'Length', cell: (recording) => <Length recording={recording} /> },
          {
            title: 'Commands',
            cell: ({ commands }) => (
              <>
                <span className="@max-[640px]:hidden">{commands}</span>
                <span className="@min-[640px]:hidden">{count(commands, 'command')}</span>
              </>
            ),
          },
          {
            title: '',
            cell: ({ runId, startTime }) => (
              <Actions>
                <ButtonLink word="Show" label={`Show the recording from ${startTime ? when(startTime) : 'then'}`} to="/nodes/terminal/$id" params={{ id: runId }} />
              </Actions>
            ),
          },
        ]}
      />
    </Section>
  )
}

const Player = lazy(() => withScreenFont(import('./recording-player')))

/** What somebody has seen in the terminal. */
export function RecordingPage() {
  const { id } = useParams({ from: '/nodes/terminal/$id' })
  return (
    <Suspense fallback={<Waiting />}>
      <Player run={id} />
    </Suspense>
  )
}
