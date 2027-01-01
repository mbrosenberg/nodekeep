import { type NodeService, ServiceVerdict } from '../gen/nodekeep/v1/node_pb'
import { searchText } from './security-filter'

/** What somebody can choose among the services of the node. */
export const serviceParts = [
  { only: undefined, title: 'All', has: () => true },
  { only: 'listen', title: 'Listen', has: ({ ports }: NodeService) => ports.length > 0 },
  { only: 'unneeded', title: 'Not needed here', has: ({ verdict }: NodeService) => verdict === ServiceVerdict.NOT_NEEDED },
] as const

/** What the address of the page says about the services that it shows. */
export interface ServiceFilter {
  text?: string
  only?: (typeof serviceParts)[number]['only']
}

export const readServiceFilter = ({ text, only }: Record<string, unknown>): ServiceFilter => ({ text: searchText(text), only: serviceParts.find((part) => part.only === only)?.only })

/** Whether a service has all words of a search in its name or in what it does. */
export function isWanted({ name, description, purpose, about }: NodeService, text = '') {
  const all = `${name} ${description} ${purpose} ${about}`.toLowerCase()
  return text.toLowerCase().split(/\s+/).every((word) => all.includes(word))
}
