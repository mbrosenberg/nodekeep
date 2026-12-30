import { FitAddon } from '@xterm/addon-fit'
import { Terminal as Screen } from '@xterm/xterm'
import '@xterm/xterm/css/xterm.css'
import { useEffect, useRef } from 'react'
import { api, messageOf } from '../api'
import { useNotice } from './notice-context'

/** The shell of a run. Only the user who has opened it can see and use it. */
export default function Terminal({ run }: { run: string }) {
  const box = useRef<HTMLDivElement>(null)
  const notice = useNotice()
  useEffect(() => {
    if (!box.current) return
    const abort = new AbortController()
    const screen = new Screen({
      fontFamily: "'Geist Mono Variable', ui-monospace, monospace",
      fontSize: 13,
      cursorBlink: true,
      theme: { background: '#050505', foreground: '#f4f4f4', cursor: '#63e6b8', selectionBackground: '#2c4a40' },
    })
    const fit = new FitAddon()
    screen.loadAddon(fit)
    screen.open(box.current)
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
    screen.onData((input) => {
      queue += input
      void send()
    })
    screen.onResize(({ cols, rows }) => {
      api.writeTerminal({ runId: run, columns: cols, rows }, { signal: abort.signal }).catch(() => undefined)
    })
    const observer = new ResizeObserver(() => fit.fit())
    observer.observe(box.current)

    const read = async () => {
      try {
        for await (const { output } of api.streamTerminal({ runId: run }, { signal: abort.signal })) screen.write(output)
      } catch (error) {
        if (!abort.signal.aborted) screen.write(`\r\n${messageOf(error)}\r\n`)
      }
    }
    void read()
    return () => {
      abort.abort()
      observer.disconnect()
      screen.dispose()
    }
  }, [run, notice])
  return <div ref={box} role="group" aria-label="Terminal" className="border-line bg-log h-[60vh] overflow-hidden rounded-[10px] border p-3" />
}
