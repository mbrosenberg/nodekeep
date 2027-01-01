import { globSync, readFileSync } from 'node:fs'
import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test, vi } from 'vitest'
import { RiskMark } from '../pages/risk'
import { Button } from './action'
import { Status } from './parts'
import { RowContext } from './row-context'

// It listens to the browser, which is not there.
vi.mock('../api', () => ({ api: {}, Topic: {} }))
vi.mock('./use-wide', () => ({ useWide: () => true }))

const css = readFileSync(new URL('../index.css', import.meta.url), 'utf8')
const colors = new Map([...css.matchAll(/--color-([a-z0-9-]+): #([0-9a-f]{6})/g)].map(([, name = '', hex = '']) => [name, hex]))

/** How bright a color is, after WCAG. */
function brightness(name: string) {
  const hex = colors.get(name) ?? ''
  const [red = 0, green = 0, blue = 0] = [0, 2, 4]
    .map((at) => parseInt(hex.slice(at, at + 2), 16) / 255)
    .map((part) => (part <= 0.04045 ? part / 12.92 : ((part + 0.055) / 1.055) ** 2.4))
  return 0.2126 * red + 0.7152 * green + 0.0722 * blue
}

const contrast = (a: string, b: string) => {
  const [light = 0, dark = 0] = [brightness(a), brightness(b)].sort((a, b) => b - a)
  return (light + 0.05) / (dark + 0.05)
}

const grounds = ['ground-0', 'ground-1', 'ground-2', 'ground-3']

test.each(['bone-1', 'bone-2', 'bone-3', 'red', 'orange', 'yellow', 'ice'])('%s can be read on every ground', (text) => {
  for (const ground of grounds) expect(contrast(text, ground), ground).toBeGreaterThanOrEqual(4.5)
})

test('the outline of a control can be seen', () => {
  for (const ground of grounds) expect(contrast('edge', ground), ground).toBeGreaterThanOrEqual(3)
})

test('every class with a color names one that is there', () => {
  // Tailwind makes nothing of a color that it does not know, and says nothing.
  const others = /^(transparent|left|right|center|nowrap|balance|ellipsis|collapse|none|no-repeat|inherit|dashed|dotted|separate|spacing-\d|offset-\d|[trblxy](-\d+)?|\d+)$/
  const root = new URL('..', import.meta.url).pathname
  const unknown = globSync('**/*.{ts,tsx,css}', { cwd: root, exclude: (name) => name === 'gen' || name.includes('.test.') }).flatMap((file) =>
    [...readFileSync(`${root}/${file}`, 'utf8').matchAll(/(?<=[\s'"`:])(?:bg|text|border(?:-[trblxy])?|fill|stroke|decoration|outline|accent|caret)-([a-z][a-z0-9-]*)(?=[\s'"`!/;])/g)]
      .filter(([, name = '']) => !colors.has(name) && !others.test(name))
      .map(([name]) => `${file}: ${name}`),
  )
  expect(unknown).toEqual([])
})

test('only a button outside of a row is filled', () => {
  const button = <Button word="Add app" />
  expect(renderToStaticMarkup(button)).toContain('bg-bone-1')
  expect(renderToStaticMarkup(<RowContext value>{button}</RowContext>)).not.toContain('bg-bone-1')
})

test('a state has a sign that only shows, and a word', () => {
  const html = renderToStaticMarkup(<Status mark="wrong">failed</Status>)
  expect(html).toContain('<svg aria-hidden="true"')
  expect(html).toContain('>failed</span>')
})

test('nothing is no low risk', () => {
  expect(renderToStaticMarkup(<RiskMark risk={0} />)).toMatch(/>None<\/span><\/span>$/)
  expect(renderToStaticMarkup(<RiskMark risk={12} />)).toMatch(/>12<\/span><span [^>]*>Low</)
})
