import { create } from '@bufbuild/protobuf'
import { expect, test } from 'vitest'
import { Access, DeviceCertificateSchema, RouteSchema } from '../gen/nodekeep/v1/route_pb'
import { acceptOf, draftOf, placeOf, routeOf } from './routes'

const nas = create(RouteSchema, { host: 'nas.home.example.dev', port: 5001, https: true, access: Access.GROUPS, groups: ['family'], device: { title: 'NAS', address: '192.168.1.30', certificate: 'known', public: true } })

test('remembers the certificate of a device until the address leads to another one', () => {
  const draft = draftOf(nas)
  expect(routeOf({ ...draft, title: ' Box ', internet: true }, '', nas).device).toEqual({ title: 'Box', address: '192.168.1.30', certificate: 'known', public: true })
  for (const other of [{ device: '192.168.1.31' }, { port: '5002' }, { https: false }]) expect(routeOf({ ...draft, ...other }, '', nas).device).not.toHaveProperty('certificate')
  expect(routeOf(draft, '').device).not.toHaveProperty('certificate')
  expect(placeOf(routeOf({ ...draft, title: 'Box' }, '', nas))).toBe(placeOf(nas))
  expect(placeOf(routeOf({ ...draft, port: '5002' }, '', nas))).not.toBe(placeOf(nas))
})

test('leads either to an app or to a device', () => {
  const draft = { ...draftOf(), container: 'photos-web', device: '192.168.1.30', appSignsIn: true }
  expect(routeOf(draft, 'photos')).toMatchObject({ app: 'photos', container: 'photos-web', appSignsIn: true })
  expect(routeOf(draft, 'photos')).not.toHaveProperty('device')
  const device = routeOf({ ...draft, target: 'device' }, 'photos')
  expect(device).toMatchObject({ device: { address: '192.168.1.30' }, appSignsIn: false })
  expect(device).not.toHaveProperty('app')
})

test('changes only the certificate when somebody accepts another one', () => {
  const { value } = acceptOf(nas, create(DeviceCertificateSchema, { certificate: 'other' }))
  expect(value).toMatchObject({ host: nas.host, route: { host: nas.host, port: 5001, groups: ['family'], device: { title: 'NAS', address: '192.168.1.30', certificate: 'other', public: false } } })
})
