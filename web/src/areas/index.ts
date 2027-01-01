import { apps } from './apps'
import { automation } from './automation'
import { backups } from './backups'
import { network } from './network'
import { nodes } from './nodes'
import { people } from './people'
import { secrets } from './secrets'
import { security } from './security'
import { storage } from './storage'

/** All areas, in the order of the menu. Each has a line on the overview. */
export const areas = { apps, network, people, secrets, security, backups, automation, storage, nodes }

export type AreaName = keyof typeof areas
export const areaNames = Object.keys(areas) as AreaName[]
