import { render } from '@testing-library/react'
import { expect, it } from 'vitest'
import { Address } from './ui'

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
