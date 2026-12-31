import { Terminal } from '@xterm/xterm'
import '@xterm/xterm/css/xterm.css'

/** A screen that shows what a shell writes. */
export function openScreen(box: HTMLElement, options: ConstructorParameters<typeof Terminal>[0] = {}) {
  const screen = new Terminal({
    fontFamily: "'Geist Mono Variable', ui-monospace, monospace",
    fontSize: 13,
    theme: { background: '#050505', foreground: '#f4f4f4', cursor: '#63e6b8', selectionBackground: '#2c4a40' },
    ...options,
  })
  screen.open(box)
  return screen
}
