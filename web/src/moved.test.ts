import { expect, test } from 'vitest'
import { newPlaceOf } from './moved'

const where = (address: string) => {
  const { pathname, searchParams, hash } = new URL(address, 'https://home.example.test')
  const place = newPlaceOf(pathname, Object.fromEntries(searchParams), hash.slice(1))
  if (!place) return undefined
  const search = new URLSearchParams(place.search as Record<string, string>).toString()
  return [place.to, search && `?${search}`, place.hash && `#${place.hash}`].filter(Boolean).join('')
}

test.each([
  ['/platform', '/nodes/platform'],
  ['/docker?text=photos', '/storage/images?text=photos'],
  ['/docker/volumes', '/storage/volumes'],
  ['/docker/volumes/photos_data?path=2024', '/storage/files?path=2024&volume=photos_data'],
  ['/docker/volumes/photos_data/file?path=notes.txt', '/storage/files/text?path=notes.txt&volume=photos_data'],
  ['/docker/unmanaged', '/apps#not-managed'],
  ['/files?volume=photos_data&path=2024', '/storage/files?volume=photos_data&path=2024'],
  ['/files/text?folder=x', '/storage/files/text?folder=x'],
  ['/routing?from=internet', '/network/addresses?from=internet'],
  ['/routing/address?host=photos.home.example.test', '/network/address?host=photos.home.example.test'],
  ['/routing/domain', '/network/domain'],
  ['/dns', '/network/names'],
  ['/firewall', '/network/firewall'],
  ['/firewall/blocked', '/network/firewall#blocked'],
  ['/firewall/rule?id=1', '/network/firewall/rule?id=1'],
  ['/add-person', '/people/add'],
  ['/nodes/add-key', '/nodes/system/add-key'],
  ['/vpn', '/network/vpn'],
  ['/secrets/edit?path=apps%2Fphotos&name=DB_PASSWORD', '/secrets?open=apps%2Fphotos%2FDB_PASSWORD'],
  ['/secrets/edit/value?path=apps%2Fphotos&name=DB_PASSWORD', '/secrets/change?path=apps%2Fphotos&name=DB_PASSWORD'],
  ['/secrets/access', '/apps'],
  ['/secrets/reads?problems=true', '/history?problems=true&show=secrets'],
  ['/secrets/vault', '/containers/openbao'],
  ['/settings#github', '/settings/github'],
  ['/security/accepted?where=node', '/security/cves?where=node&only=accepted'],
  ['/security/place?id=@node', '/nodes/security'],
  ['/security/cves/CVE-2099-0101', '/security/cves?open=CVE-2099-0101'],
  ['/security/cves/CVE-2099-0101/', '/security/cves?open=CVE-2099-0101'],
  ['/security/cves/CVE-2099-0101/accept', '/security/cves/accept?ids=CVE-2099-0101'],
  ['/nodes/storage?disk=sda', '/storage?disk=sda'],
  ['/nodes/storage/move', '/storage/move'],
  ['/nodes/services/ssh', '/nodes/services?open=ssh'],
  ['/?days=30', '/nodes?days=30'],
  ['/automation/job', '/automation/add-job'],
  ['/automation/playbook', '/automation/add-playbook'],
  ['/runs/a1b2c3', '/history?run=a1b2c3'],
  ['/apps/photos/configuration', '/apps/photos/settings'],
  ['/apps/photos/connections', '/apps/photos/network'],
  ['/apps/photos/versions/', '/apps/photos/history'],
  ['/settings/email/photos', '/apps/photos/network#email'],
  ['/platform/', '/nodes/platform'],
])('%s leads to %s', (from, to) => expect(where(from)).toBe(to))

test.each(['/', '/apps', '/security/place?id=photos', '/security/cves', '/security/cves/accept', '/apps/photos/settings', '/constructor', '/secrets', '/automation/job?name=scan', '/automation/playbook?name=release'])('%s stays', (address) => expect(where(address)).toBeUndefined())
