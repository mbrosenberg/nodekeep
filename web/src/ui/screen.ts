import { Terminal } from '@xterm/xterm'
import '@xterm/xterm/css/xterm.css'
import { screenFont } from './screen-font'

const color = (name: string) => getComputedStyle(document.documentElement).getPropertyValue(`--color-${name}`)

/** A screen that shows what a shell writes. Its font has to be there already. */
export function openScreen(box: HTMLElement, options: ConstructorParameters<typeof Terminal>[0] = {}) {
  const screen = new Terminal({
    fontFamily: screenFont.family,
    fontSize: screenFont.size,
    theme: { background: color('ground-0'), foreground: color('bone-1'), cursor: color('ice'), selectionBackground: `${color('ice')}4d` },
    ...options,
  })
  screen.open(box)
  return screen
}
