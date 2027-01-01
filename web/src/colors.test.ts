import { readFileSync } from 'node:fs'
import { expect, test } from 'vitest'

const style = readFileSync(new URL('./index.css', import.meta.url), 'utf8')
const colors = Object.fromEntries([...style.matchAll(/--color-([\w-]+): (#[0-9a-f]{6});/g)].map(([, name = '', value = '']) => [name, value]))

/** How light a color is for the eye, as WCAG 2 defines it. */
function luminanceOf(name: string) {
  const value = colors[name]
  if (!value) throw new Error(`There is no color ${name}`)
  const [red = 0, green = 0, blue = 0] = [1, 3, 5].map((at) => {
    const part = Number.parseInt(value.slice(at, at + 2), 16) / 255
    return part <= 0.04045 ? part / 12.92 : ((part + 0.055) / 1.055) ** 2.4
  })
  return 0.2126 * red + 0.7152 * green + 0.0722 * blue
}

function contrastOf(a: string, b: string) {
  const [dark = 0, light = 0] = [luminanceOf(a), luminanceOf(b)].toSorted((a, b) => a - b)
  return (light + 0.05) / (dark + 0.05)
}

const grounds = ['ground-0', 'ground-1', 'ground-2', 'ground-3']
const pairs = (fronts: string[], backs: string[]) => fronts.flatMap((front) => backs.map((back): [string, string] => [front, back]))

test.each([
  ...pairs(['bone-1', 'bone-2', 'bone-3', 'red', 'orange', 'yellow', 'green', 'ash', 'ice'], grounds),
  // The filled button, at rest, under the pointer, and while it is pressed.
  ...pairs(['ground-1'], ['bone-1', 'filled-hover', 'filled-pressed']),
  // What is written in the parts of a scale.
  ...pairs(['ground-0'], ['ash', 'bone-1', 'red', 'orange', 'yellow']),
])('text in %s is easy to read on %s', (text, ground) => expect(contrastOf(text, ground)).toBeGreaterThanOrEqual(4.5))

test.each(pairs(['edge'], grounds))('the %s of a control is easy to see on %s', (edge, ground) => expect(contrastOf(edge, ground)).toBeGreaterThanOrEqual(3))

test('the pictures in the style have a color of the list', () => {
  // A picture in the style cannot use a name.
  const inPictures = [...style.matchAll(/stroke='%23([0-9a-f]{6})'/g)].map(([, value]) => `#${value}`)
  expect(inPictures.length).toBeGreaterThan(0)
  for (const value of inPictures) expect(Object.values(colors)).toContain(value)
})
