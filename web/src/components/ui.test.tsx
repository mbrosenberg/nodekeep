import { fireEvent, render, screen, within } from '@testing-library/react'
import { expect, it, vi } from 'vitest'
import { Drawer } from './Drawer'
import { Modal } from './Modal'
import { Cell, Row, Table } from './Table'
import { Address, Button, FilterButtons, Select } from './ui'

it.each([
  ['rest:https://backup.example.net/node', ['rest:https://', 'backup.example.net/', 'node']],
  ['git@git.example.net:alex/nodekeep-config.git', ['git@', 'git.example.net:alex/', 'nodekeep-config.git']],
  ['/srv/backups', ['/', 'srv/', 'backups']],
  ['nodekeep-config', ['nodekeep-config']],
  ['', []],
])('wraps %s between its parts only', (address, parts) => {
  const { container } = render(<Address>{address}</Address>)
  // Copying the text must yield the address without changes.
  expect(container.textContent).toBe(address)
  expect(container.querySelector('span')?.innerHTML.split('<wbr>').filter(Boolean)).toEqual(parts)
})

it('has controls that are large enough for a finger on small screens', () => {
  const onChange = vi.fn()
  render(
    <>
      <Button>Start</Button>
      <FilterButtons options={[{ value: 'all', label: 'All', count: 2 }, { value: 'failed', label: 'Failed', count: 1, tone: 'fail' }]} value="all" onChange={onChange} />
      <Select label="Kind" all="All kinds" options={{ sync: 'Sync' }} value="" onChange={onChange} />
    </>,
  )
  for (const control of [...screen.getAllByRole('button'), screen.getByRole('combobox')]) {
    expect(control.className).toContain('touch-target')
  }
  // The filters stay on one line, which scrolls.
  const filter = screen.getByRole('button', { name: 'Failed 1' })
  expect(filter.parentElement?.className).toContain('scroll-row')
  fireEvent.click(filter)
  fireEvent.change(screen.getByRole('combobox', { name: 'Kind' }), { target: { value: 'sync' } })
  expect(onChange.mock.calls).toEqual([['failed'], ['sync']])
})

it('shows the title and the status of a row before its other values on small screens', () => {
  render(
    <Table label="Things" columns={[{ title: 'Name' }, { title: 'Size' }, { title: 'Status' }]}>
      <Row>
        <Cell label="Name" place="title">
          One
        </Cell>
        <Cell label="Size">5 MiB</Cell>
        <Cell label="Status" place="status">
          Running
        </Cell>
      </Row>
    </Table>,
  )
  const cells = within(screen.getByRole('table', { name: 'Things' })).getAllByRole('cell')
  // The order in the document is that of the columns.
  expect(cells.map((cell) => cell.textContent)).toEqual(['NameOne', 'Size5 MiB', 'StatusRunning'])
  expect(cells.map((cell) => /(?:^| )order-(\d)/.exec(cell.className)?.[1])).toEqual(['1', '3', '1'])
})

it('leaves a panel open if the question inside it is canceled', () => {
  const closePanel = vi.fn()
  const cancelQuestion = vi.fn()
  render(
    <Drawer title="Panel" onClose={closePanel}>
      <Modal title="Question" icon="lock" footer={null} onClose={cancelQuestion}>
        Sure?
      </Modal>
    </Drawer>,
  )
  // What Escape does. The browser tells only the dialog that it closes.
  fireEvent(screen.getByRole('dialog', { name: 'Question' }), new Event('cancel', { cancelable: true }))
  expect(cancelQuestion).toHaveBeenCalledTimes(1)
  expect(closePanel).not.toHaveBeenCalled()
  fireEvent(screen.getByRole('dialog', { name: 'Panel' }), new Event('cancel', { cancelable: true }))
  expect(closePanel).toHaveBeenCalledTimes(1)
})
