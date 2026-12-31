import { durationMs, timestampMs } from '@bufbuild/protobuf/wkt'
import { useParams } from '@tanstack/react-router'
import { lazy, type ReactNode, Suspense } from 'react'
import type { GetNodeTerminalResponse, Recording } from '../gen/nodekeep/v1/terminal_pb'
import { Button, ButtonLink } from '../ui/action'
import { count, roughly, when } from '../ui/format'
import { Empty, Item, Load, Section, Status, Table } from '../ui/parts'
import { useNow } from '../ui/use-now'
import { NodeFrame } from './node'
import { Length } from './recording-length'
import { type Switch, useNodeTerminal, useTerminalSwitch } from './use-node-terminal'

// Few people ever open one, and it is as large as everything else together.
const Terminal = lazy(() => import('../ui/terminal'))

export function NodeTerminalPage() {
  const change = useTerminalSwitch()
  const button = (word: Switch) => <Button word={word} disabled={change.isPending} onClick={() => change.mutate(word)} />
  return (
    <NodeFrame>
      <Load from={useNodeTerminal()}>
        {(terminal) => (
          <>
            {terminal.endTime ? (
              <On terminal={terminal} end={timestampMs(terminal.endTime)} button={button('Turn off')}>
                {change.isPending ? <Opening /> : <Item title="No shell is open" action={button('Open terminal')}>It ends with “exit”, or when no page has shown it for half a minute.</Item>}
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

const Opening = () => (
  <p role="status" className="text-muted">
    Loading
  </p>
)

function Off({ terminal: { blocked, lifetime }, button }: { terminal: GetNodeTerminalResponse; button: ReactNode }) {
  if (blocked) return <Empty>{blocked}</Empty>
  return (
    <Item title="The terminal is off" action={button}>
      It makes you root on this node for {lifetime && roughly(durationMs(lifetime))}. You can change and delete everything there, also Nodekeep itself, and nothing takes that back. It turns off earlier if you sign out, or if Nodekeep restarts. What it shows is recorded.
    </Item>
  )
}

/** children stands in the place of the shell while there is none. */
function On({ terminal: { person, own, blocked, runId }, end, button, children }: { terminal: GetNodeTerminalResponse; end: number; button: ReactNode; children: ReactNode }) {
  return (
    <section aria-label="Terminal" className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center gap-x-5 gap-y-2">
        <Status tone="high">
          <span className="text-ink">
            On{!own && ` for ${person}`}, <Left end={end} />
          </span>
        </Status>
        <span className="text-muted min-w-0 flex-1 basis-60">Everything is recorded. Only administrators at home or in the VPN.</span>
        {button}
      </div>
      {blocked ? <Empty>{blocked}</Empty> : own && (runId ? <Shell run={runId} /> : children)}
    </section>
  )
}

/** A component of its own, because it changes each second. */
function Left({ end }: { end: number }) {
  return `ends in ${roughly(end - useNow())}`
}

function Shell({ run }: { run: string }) {
  return (
    <Suspense fallback={<Opening />}>
      <Terminal run={run} />
    </Suspense>
  )
}

function Recordings({ recordings }: { recordings: Recording[] }) {
  return (
    <Section title="Recordings" note="kept for one year, also in the history">
      <Table
        label="Recordings"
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
                <span className="max-md:hidden">{commands}</span>
                <span className="md:hidden">{count(commands, 'command')}</span>
              </>
            ),
          },
          {
            title: '',
            cell: ({ runId, startTime }) => (
              <div className="flex justify-end">
                <ButtonLink word="Show" label={`Show the recording from ${startTime ? when(startTime) : 'then'}`} to="/nodes/terminal/$id" params={{ id: runId }} />
              </div>
            ),
          },
        ]}
      />
    </Section>
  )
}

const Player = lazy(() => import('./recording-player'))

/** What somebody has seen in the terminal. */
export function RecordingPage() {
  const { id } = useParams({ from: '/nodes/terminal/$id' })
  return (
    <Suspense fallback={<Opening />}>
      <Player run={id} />
    </Suspense>
  )
}
