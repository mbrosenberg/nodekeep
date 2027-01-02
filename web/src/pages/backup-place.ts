import type { BackupTarget } from '../gen/nodekeep/v1/backup_pb'

/** What a place for backups is called in a list, what it is, and where on it the backups are. */
export function describePlace({ place, title }: BackupTarget): { name: string; kind: string; folder: string } {
  switch (place.case) {
    case 'folder':
      return place.value.disk ? { name: place.value.diskName || title, kind: 'A disk on this node', folder: place.value.path } : { name: place.value.path, kind: 'A folder of this node', folder: '' }
    case 'server':
      return { name: place.value.host, kind: 'A server, over SFTP', folder: place.value.path }
    case 'bucket':
      return { name: place.value.name, kind: `A bucket at ${place.value.endpoint.replace(/^https?:\/\//, '')}`, folder: place.value.path }
    default:
      return { name: title, kind: 'A REST server of restic', folder: '' }
  }
}
