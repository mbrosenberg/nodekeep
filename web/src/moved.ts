import { nodeTarget } from './pages/place-link'

interface Place {
  to: string
  search?: Record<string, unknown>
  hash?: string
}

/** Where a page is now whose address has changed. Bookmarks and old messages still have the other one. */
const moved: Record<string, Place> = {
  '/platform': { to: '/nodes/platform' },
  '/docker': { to: '/storage/images' },
  '/docker/volumes': { to: '/storage/volumes' },
  '/docker/unmanaged': { to: '/apps', hash: 'not-managed' },
  '/files': { to: '/storage/files' },
  '/files/text': { to: '/storage/files/text' },
  '/routing': { to: '/network/addresses' },
  '/routing/address': { to: '/network/address' },
  '/routing/domain': { to: '/network/domain' },
  '/dns': { to: '/network/names' },
  '/firewall': { to: '/network/firewall' },
  '/firewall/blocked': { to: '/network/firewall', hash: 'blocked' },
  '/firewall/rule': { to: '/network/firewall/rule' },
  '/add-person': { to: '/people/add' },
  '/nodes/add-key': { to: '/nodes/system/add-key' },
  '/vpn': { to: '/network/vpn' },
  '/secrets/edit/value': { to: '/secrets/change' },
  '/secrets/access': { to: '/apps' },
  '/secrets/reads': { to: '/history', search: { show: 'secrets' } },
  '/secrets/vault': { to: '/containers/openbao' },
  '/security/accepted': { to: '/security/cves', search: { only: 'accepted' } },
  '/nodes/storage': { to: '/storage' },
  '/nodes/storage/move': { to: '/storage/move' },
}

const partsOfApp: Record<string, string> = { configuration: 'settings', connections: 'network', versions: 'history' }

const textOf = (value: unknown) => (typeof value === 'string' ? value : '')

/** Returns where an address leads that no page has any more. What it asks for stays. */
export function newPlaceOf(pathname: string, search: Record<string, unknown>, hash = ''): Place | undefined {
  // The page of the node has what a scan has found in it.
  if (pathname === '/security/place' && search.id === nodeTarget) return { to: '/nodes/security', search: {} }
  // How busy the node was over a longer time belongs to the node.
  if (pathname === '/' && search.days !== undefined) return { to: '/nodes', search }
  // A secret opens in the list of all of them.
  if (pathname === '/secrets/edit') return { to: '/secrets', search: { open: `${textOf(search.path)}/${textOf(search.name)}` } }
  // A vulnerability opens in the list of all of them, where somebody can accept it too.
  const [, cve, accept] = /^\/security\/cves\/([^/]+)(\/accept)?\/?$/.exec(pathname) ?? []
  if (cve && (accept || cve !== 'accept')) return accept ? { to: '/security/cves/accept', search: { ids: [decodeURIComponent(cve)] } } : { to: '/security/cves', search: { open: decodeURIComponent(cve) } }
  // A new job and a new playbook have pages of their own.
  if (pathname === '/automation/job' && !search.name) return { to: '/automation/add-job' }
  if (pathname === '/automation/playbook' && !search.name) return { to: '/automation/add-playbook' }
  // A run is in the panel, over the history that has it too. Messages have such links.
  const [, run] = /^\/runs\/([^/]+)\/?$/.exec(pathname) ?? []
  if (run) return { to: '/history', search: { run: decodeURIComponent(run) } }
  // The tokens open in the panel. Messages have such links too.
  if (pathname === '/settings' && hash === 'github') return { to: '/settings/github', search }
  // What an app had on other pages is on its own one.
  const [, app = '', part = ''] = /^\/apps\/([^/]+)\/(configuration|connections|versions)\/?$/.exec(pathname) ?? /^\/settings\/email\/([^/]+)()\/?$/.exec(pathname) ?? []
  if (app) return { to: `/apps/${app}/${partsOfApp[part] ?? 'network'}`, search, ...(part ? {} : { hash: 'email' }) }
  // The files of a volume are among all files.
  const [, volume, file] = /^\/docker\/volumes\/([^/]+)(\/file)?\/?$/.exec(pathname) ?? []
  if (volume) return { to: file ? '/storage/files/text' : '/storage/files', search: { ...search, volume: decodeURIComponent(volume) } }
  // A service opens in the list of all of them.
  const [, service] = /^\/nodes\/services\/([^/]+)\/?$/.exec(pathname) ?? []
  if (service) return { to: '/nodes/services', search: { open: decodeURIComponent(service) } }
  const path = pathname.length > 1 && pathname.endsWith('/') ? pathname.slice(0, -1) : pathname
  const place = Object.hasOwn(moved, path) ? moved[path] : undefined
  return place && { ...place, search: { ...search, ...place.search } }
}
