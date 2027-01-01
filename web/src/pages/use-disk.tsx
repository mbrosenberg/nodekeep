import type { Disk } from '../gen/nodekeep/v1/node_pb'
import { useDraft } from '../ui/draft'
import { Choice, type Option, SaveOrCancel, SelectField, TextField } from '../ui/form'
import { useForm } from '../ui/propose'
import { contentOf, keyOf, titleOf } from './disks'

const erase = 'erase'

/** The form opens below the table, which can be out of sight on a phone. */
const show = (form: HTMLFormElement | null) => form?.scrollIntoView({ block: 'nearest' })

/** Puts a disk into use, with a new file system or with what is on it. It can take the place of a missing one. */
export function UseDisk({ disk, missing }: { disk: Disk; missing: string[] }) {
  const kept = disk.parts.filter((part) => part.uuid)
  const others = disk.parts.filter((part) => !part.uuid)
  const options: Option<string>[] = kept.map((part) => ({
    value: part.uuid,
    title: 'Keep what is on it',
    text: `Nodekeep finds ${contentOf(part)}.${part.fileSystem === 'exfat' ? ' It does not know who owns a file, which some apps need.' : ''}`,
  }))
  if (disk.id) options.unshift({ value: erase, title: 'Erase it', text: `Everything on the disk is gone${others.length > 0 ? `, also ${others.map(contentOf).join(', and ')}` : ''}. Nobody can bring it back.${disk.serialNumber ? ` The disk has the serial number ${disk.serialNumber}.` : ''}` })
  const { draft, change, savedBy } = useDraft(`disk ${keyOf(disk)}`, { name: '', fileSystem: 'ext4', content: options.length === 1 ? options[0]?.value : undefined })
  const { propose, cancel } = useForm({ to: '/storage' }, { savedBy })
  const { name, fileSystem, content } = draft
  const hint = missing.includes(name)
    ? `It takes the place of the missing disk ${name}.`
    : `Apps and backups find it at /srv/${name || 'media'}.${missing.length > 0 ? ` To replace a missing disk, use its name: ${missing.join(', ')}.` : ''}`
  const title = `Use ${titleOf(disk, disk.model)}`
  return (
    <form
      aria-label={title}
      ref={show}
      className="raised flex scroll-m-20 flex-col gap-5 p-4"
      onSubmit={(event) => {
        event.preventDefault()
        if (content) propose.mutate({ case: 'useDisk', value: { name, content: content === erase ? { case: 'erase', value: { id: disk.id, fileSystem } } : { case: 'keep', value: content } } })
      }}
    >
      <h2 className="type-heading">{title}</h2>
      <div className="grid gap-4 md:grid-cols-2">
        <TextField title="Name" value={name} required placeholder="media" hint={hint} onChange={(name) => change({ name: name.toLowerCase() })} />
        {content !== undefined && content !== erase ? null : (
          <SelectField title="File system" value={fileSystem} onChange={(fileSystem) => change({ fileSystem })} options={['ext4', 'btrfs', 'xfs'].map((name) => [name, name])} />
        )}
      </div>
      <Choice label="What happens to the files on it" options={options} value={content} onChange={(content) => change({ content })} />
      <SaveOrCancel word="Use disk" cancel={cancel} disabled={content === undefined} pending={propose.isPending} />
    </form>
  )
}
