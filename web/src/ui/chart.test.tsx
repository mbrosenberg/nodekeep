import { type Timestamp, timestampFromDate, timestampMs } from '@bufbuild/protobuf/wkt'
import { renderToStaticMarkup } from 'react-dom/server'
import { expect, test } from 'vitest'
import { Chart } from './chart'
import { shortDay } from './format'

const day = (date: number) => timestampFromDate(new Date(2026, 11, date, 12))
const chart = (last: Timestamp, until: Timestamp) =>
  renderToStaticMarkup(<Chart title="CPU" points={[{ time: day(1), value: 90 }, { time: last, value: 45 }]} format={(value) => `${value} %`} at={(time) => `on ${shortDay(time)}`} ends={shortDay} until={timestampMs(until)} />)

test('the last value is the one of now', () => {
  expect(chart(day(20), day(20))).toContain('aria-label="CPU: now 45 %, highest 90 %"')
})

test('a container that has stopped has no value of now', () => {
  const html = chart(day(11), day(21))
  expect(html).toContain('aria-label="CPU: on 11 Dec 45 %, highest 90 %"')
  // The line ends in the middle, and the axis today.
  expect(html).toMatch(/<polyline points="4\.0,\S+ 300\.0,/)
  expect(html).toContain('<span>1 Dec</span>')
  expect(html).toContain('<span>21 Dec</span>')
})
