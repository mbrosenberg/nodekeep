import { useMutation } from '@tanstack/react-query'
import { files, messageOf } from '../api'
import type { BackupPath } from '../gen/nodekeep/v1/backup_pb'
import { Button } from './action'
import { useNotice } from './notice-context'
import { saveFile } from './save-file'

/** Fetches a file of a backup, and lets the browser save it. */
export function DownloadButton({ subject, name, from }: { subject: string; name: string; from: Pick<BackupPath, 'id' | 'part' | 'path'> }) {
  const notice = useNotice()
  const download = useMutation({
    mutationFn: async () => {
      // The browser can keep a blob on its disk.
      const pieces: Blob[] = []
      for await (const { content } of files.downloadBackup({ file: from })) pieces.push(new Blob([content as Uint8Array<ArrayBuffer>]))
      saveFile(name, new Blob(pieces))
    },
    onError: (error) => notice(messageOf(error)),
  })
  return <Button quiet word="Download" label={`Download ${subject}`} disabled={download.isPending} onClick={() => download.mutate()} />
}
