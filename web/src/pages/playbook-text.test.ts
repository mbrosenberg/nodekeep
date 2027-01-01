import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { AppSourceSchema } from '../gen/nodekeep/v1/app_pb'
import { PlaybookSchema } from '../gen/nodekeep/v1/automation_pb'
import { isOfGitHub, savedText, textOf } from './playbook-text'

const source = create(AppSourceSchema, { repository: 'example/ops', ref: 'next' })
const playbook = create(PlaybookSchema, { source, path: 'deploy/release.yml', secrets: ['apps/shop/TOKEN'], origin: { commit: 'abc' } })

test('names the commit of a file that nobody has changed, and no text', () => {
  const text = textOf(playbook, 'file')
  expect(isOfGitHub(text)).toBe(true)
  expect(savedText(text)).toEqual({ source, path: 'deploy/release.yml', commit: 'abc', secrets: ['apps/shop/TOKEN'] })
})

test('sends a text that somebody has changed, and on which commit it is based', () => {
  const text = { ...textOf(playbook, 'file'), content: 'mine' }
  expect(isOfGitHub(text)).toBe(false)
  expect(savedText(text)).toEqual({ source, path: 'deploy/release.yml', commit: 'abc', content: 'mine' })
})

test('sends a text that was written here', () => {
  expect(savedText(textOf(undefined, 'mine'))).toEqual({ source: undefined, path: '', commit: '', content: 'mine' })
})
