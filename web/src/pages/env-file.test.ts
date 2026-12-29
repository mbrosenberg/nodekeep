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
