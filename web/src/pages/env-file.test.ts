import { expect, test } from 'vitest'
import { parseEnv } from './env-file'

test('reads the values of an .env file', () => {
  expect(parseEnv('# comment\nA=1\nexport B="two words"\r\nC=\nD=x # note\nE=\'a#b\'\nF=a=b\nG="p # q" # "note"\nnot a line\nA=2')).toEqual([
    { name: 'A', value: '2' },
    { name: 'B', value: 'two words' },
    { name: 'D', value: 'x' },
    { name: 'E', value: 'a#b' },
    { name: 'F', value: 'a=b' },
    { name: 'G', value: 'p # q' },
  ])
})

test('takes no comment for a value', () => {
  expect(parseEnv('A= # choose one\nB=\t# another\nC=#1a2b3c\nD="" # empty\nE=x')).toEqual([
    { name: 'C', value: '#1a2b3c' },
    { name: 'E', value: 'x' },
  ])
})

test('reads a value over several lines', () => {
  const key = '-----BEGIN KEY-----\nabc=\nZm9v==\n-----END KEY-----'
  expect(parseEnv(`A=1\r\nKEY="${key.replaceAll('\n', '\r\n')}" # the key\r\nB='two\n\nlines'\nC="open\nD=it's`)).toEqual([
    { name: 'A', value: '1' },
    { name: 'KEY', value: key },
    { name: 'B', value: 'two\n\nlines' },
    { name: 'C', value: '"open' },
    { name: 'D', value: "it's" },
  ])
})
