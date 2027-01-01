import type { Device } from '../gen/nodekeep/v1/people_pb'

export const nameOfDevice = ({ browser }: Device) => browser || 'A browser'
