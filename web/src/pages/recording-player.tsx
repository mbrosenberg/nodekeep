import type { Terminal } from '@xterm/xterm'
import { useEffect, useRef, useState } from 'react'
import { files, useCall } from '../api'
import type { Recording, RecordingEvent } from '../gen/nodekeep/v1/terminal_pb'
import { Button } from '../ui/action'
import { count, when } from '../ui/format'
import { Load, Note, Page } from '../ui/parts'
import { openScreen } from '../ui/screen'
import { Length } from './recording-length'
import { pauses, type Shown, wholeOf } from './replay'

interface Recorded {
  recording?: Recording
  problem: string
  events: RecordingEvent[]
}

async function load(run: string, signal: AbortSignal) {
  const recorded: Recorded = { problem: '', events: [] }
  for await (const { recording, problem, events } of files.streamRecording({ runId: run }, { signal })) {
    recorded.recording ??= recording
    recorded.problem ||= problem
    for (const event of events) recorded.events.push(event)
  }
  return recorded
}

/** How much the screen draws at once, so that the page still answers. */
const portion = 1 << 16

/** Shows something, and waits until the screen has it. A new size would otherwise overtake what was written before. */
async function show(screen: Terminal, { output, columns, rows }: Shown) {
  if (columns) screen.resize(columns, rows)
  for (let start = 0; start < output.length; start += portion) {
    await new Promise<void>((done) => screen.write(output.slice(start, start + portion), done))
  }
}

/** Shows a recording as a whole, to read and scroll, or plays it from its beginning. */
export default function RecordingPlayer({ run }: { run: string }) {
  const recorded = useCall(['recording', run], (signal) => load(run, signal))
  const [playing, setPlaying] = useState(false)
  return (
    <Page
      title="Recording"
      path={[{ title: 'Nodes', link: { to: '/nodes' } }, { title: 'Terminal', link: { to: '/nodes/terminal' } }]}
      actions={recorded.data && <Button word={playing ? 'Stop' : 'Play'} onClick={() => setPlaying(!playing)} />}
    >
      <Load from={recorded}>
        {({ recording, problem, events }) => (
          <>
            {problem && <Note title="Do not rely on this recording">{problem}</Note>}
            {recording && (
              <p>
                {recording.person}, {recording.startTime && when(recording.startTime)}, <Length recording={recording} />, {count(recording.commands, 'command')}
              </p>
            )}
            <Playback key={String(playing)} events={events} playing={playing} onEnd={() => setPlaying(false)} />
          </>
        )}
      </Load>
    </Page>
  )
}

function Playback({ events, playing, onEnd }: { events: RecordingEvent[]; playing: boolean; onEnd: () => void }) {
  const box = useRef<HTMLDivElement>(null)
  const end = useRef(onEnd)
  useEffect(() => {
    end.current = onEnd
  }, [onEnd])
  useEffect(() => {
    if (!box.current) return
    const screen = openScreen(box.current, { disableStdin: true, cursorInactiveStyle: 'none', scrollback: 100_000, scrollOnEraseInDisplay: !playing })
    const abort = new AbortController()
    const play = async () => {
      const waits = playing ? pauses(events) : []
      for (const [index, event] of (playing ? events : wholeOf(events)).entries()) {
        const wait = waits[index]
        if (wait) await new Promise((done) => setTimeout(done, wait))
        if (abort.signal.aborted) return
        await show(screen, event)
      }
      if (playing && !abort.signal.aborted) end.current()
    }
    void play()
    return () => {
      abort.abort()
      screen.dispose()
    }
  }, [events, playing])
  return (
    <div role="group" aria-label="Recording" className="plate overflow-x-auto p-3">
      <div ref={box} className="w-max" />
    </div>
  )
}
