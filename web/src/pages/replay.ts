import { durationMs } from '@bufbuild/protobuf/wkt'
import type { RecordingEvent } from '../gen/nodekeep/v1/terminal_pb'

/** Where nothing happened for longer, somebody only thought. */
const longestPause = 1_000

/** How long to wait before each event, in milliseconds. */
export const pauses = (events: RecordingEvent[]) => {
  const times = events.map(({ offset }) => (offset ? durationMs(offset) : 0))
  return times.map((time, index) => Math.min(longestPause, Math.max(0, time - (times[index - 1] ?? 0))))
}

/** What the screen shows next: some output, or another size of the window. */
export type Shown = Pick<RecordingEvent, 'output' | 'columns' | 'rows'>

const escape = '\\u001b'
/** What a program writes to forget what has scrolled out of the window. */
const forget = new RegExp(`${escape}\\[3J`, 'g')
/** What wipes the window, begins anew, or changes between the usual screen and that of an editor. */
const wipe = new RegExp(`${escape}(?:\\[H${escape}\\[0?J|c|\\[\\?(?:47|1047|1049)[hl])`, 'g')

/**
 * A recording as a whole, to read. Programs can wipe what they have shown before, such as clear, or
 * show it on a screen of its own, such as an editor. Here, all of it scrolls up instead, if the screen
 * scrolls when somebody erases it.
 */
export function wholeOf(events: RecordingEvent[]) {
  const whole: Shown[] = []
  let output: string[] = []
  const flush = () => {
    if (output.length > 0) whole.push({ output: output.join('').replace(forget, '').replace(wipe, '\u001b[2J\u001b[H'), columns: 0, rows: 0 })
    output = []
  }
  for (const event of events) {
    if (event.columns) {
      flush()
      whole.push(event)
    } else output.push(event.output)
  }
  flush()
  // The last window can be too small to read, and the first one too narrow for what came later.
  const largest = (size: 'columns' | 'rows') => events.reduce((most, event) => Math.max(most, event[size]), 0)
  if (whole.length > 0) whole.push({ output: '', columns: largest('columns'), rows: largest('rows') })
  return whole
}
