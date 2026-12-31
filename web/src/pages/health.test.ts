import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { type HealthProblem, HealthProblemKind as Kind, HealthProblemSchema } from '../gen/nodekeep/v1/node_pb'
import { hardware } from './health'

const problem = (kind: Kind, ...subjects: string[]) => create(HealthProblemSchema, { kind, subjects })

test.each<[string, HealthProblem[], string, string, string | undefined, string]>([
  ['is good without a problem', [], 'Good', 'Disks, memory, heat, power', undefined, '/nodes'],
  ['names what is wrong', [problem(Kind.DISK_FAILS)], '1 disk fails', 'Everything else is good', 'critical', '/nodes/storage'],
  ['counts what is wrong in the same way', [problem(Kind.DISK_FULL, '/'), problem(Kind.DISK_FULL, '/srv/media')], '2 full disks', 'Everything else is good', 'high', '/nodes/storage'],
  ['begins with the worst one', [problem(Kind.DISK_FAILS), problem(Kind.HEAT), problem(Kind.POWER)], '1 disk fails', 'And 2 other problems', 'critical', '/nodes/storage'],
  ['counts each service', [problem(Kind.SERVICES, 'cron', 'smbd')], '2 services fail', 'Everything else is good', 'high', '/nodes/services'],
])('%s', (_, problems, value, text, tone, to) => {
  const got = hardware(problems)
  expect([got.value, got.text, got.tone, got.link.to]).toEqual([value, text, tone, to])
})
