import { areas } from '../areas'
import { markOf } from '../areas/area'
import { useOverview } from '../areas/use-overview'
import type { EntryName } from './sections'

const isArea = (name: EntryName): name is keyof typeof areas => name in areas

/** Says for an entry of the menu, or for one of its tabs, whether something there is not as it should be. */
export function useMarks() {
  const all = useOverview().data
  return (name: EntryName, tab?: string) => (all && isArea(name) ? markOf(areas[name], all, tab) : undefined)
}
