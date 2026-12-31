import { FitAddon } from '@xterm/addon-fit'
import { useEffect, useRef } from 'react'
import { api, follow, isFinal, messageOf } from '../api'
import { useNotice } from './notice-context'
import { openScreen } from './screen'

/** The shell of a run. Only the user who has opened it can see and use it. */
export default function Terminal({ run }: { run: string }) {
  const box = useRef<HTMLDivElement>(null)
  const notice = useNotice()
  useEffect(() => {
    if (!box.current) return
    const abort = new AbortController()
    const screen = openScreen(box.current, { cursorBlink: true })
    const fit = new FitAddon()
    screen.loadAddon(fit)
    screen.focus()

    // One request after the other, so that the input arrives in the order in which it was typed.
    let queue = ''
    let sending = false
    const send = async () => {
      if (sending) return
      sending = true
      try {
        while (queue && !abort.signal.aborted) {
          const input = new TextEncoder().encode(queue)
          queue = ''
          await api.writeTerminal({ runId: run, input }, { signal: abort.signal })
        }
      } catch (error) {
        if (!abort.signal.aborted) notice(messageOf(error))
      }
      sending = false
    }
    // A program can ask the screen something, which answers as if somebody had typed that. Once the
    // program has ended, a second answer would be in the next command.
    let repeating = false
    screen.onData((input) => {
      if (repeating) return
      queue += input
      void send()
    })
    screen.onResize(({ cols, rows }) => {
      api.writeTerminal({ runId: run, columns: cols, rows }, { signal: abort.signal }).catch(() => undefined)
    })
    const observer = new ResizeObserver(() => fit.fit())
    observer.observe(box.current)

    // A shell goes on for a while without the page, so it tries again after a lost connection.
    const reading = new AbortController()
    abort.signal.addEventListener('abort', () => reading.abort())
    void follow(reading.signal, async () => {
      let heard = false
      try {
        for await (const { output, shown } of api.streamTerminal({ runId: run }, { signal: abort.signal })) {
          if (!heard) screen.reset() // Each connection begins with what was there before.
          heard = true
          if (shown) screen.write('', () => (repeating = true))
          screen.write(output, () => (repeating = false))
        }
        reading.abort()
      } catch (error) {
        if (isFinal(error)) {
          reading.abort()
          screen.write(`\r\n${messageOf(error)}\r\n`)
        }
      }
      return heard
    })
    return () => {
      abort.abort()
      observer.disconnect()
      screen.dispose()
    }
  }, [run, notice])
  // The screen fits itself into its box, of which it does not see the padding.
  return (
    <div role="group" aria-label="Terminal" className="border-line bg-log h-[50vh] overflow-hidden rounded-[10px] border p-3">
      <div ref={box} className="h-full" />
    </div>
  )
}
