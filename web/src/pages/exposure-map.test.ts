import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { GetFirewallResponseSchema } from '../gen/nodekeep/v1/firewall_pb'
import { Reach } from '../gen/nodekeep/v1/security_pb'
import { ListWorkloadsResponseSchema } from '../gen/nodekeep/v1/workload_pb'
import { mapOf } from './exposure-map'

const workloads = create(ListWorkloadsResponseSchema, {
  apps: [{ name: 'photos', title: 'Photos', routes: [{ host: 'photos.home.example.dev', container: 'photos-web' }], containers: [{ name: 'photos-web' }, { name: 'photos-db' }] }],
})
const behind = (reach: Reach) => {
  const firewall = create(GetFirewallResponseSchema, { on: true, ports: [{ owner: 'traefik', port: 443, reach: Reach.HOME }, { owner: 'photos-db', port: 5432, reach }] })
  return mapOf(firewall, workloads, []).places.find((place) => place.id === 'behind photos')?.text
}

test('says that only the app reaches a container without an open port', () => {
  expect(behind(Reach.CONTAINERS)).toBe('Only this app reaches it')
  expect(behind(Reach.HOME)).toBe('Has an open port of its own')
})
