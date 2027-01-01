import { useMutation } from '@tanstack/react-query'
import type { ReactNode } from 'react'
import { api, messageOf } from '../api'
import type { Upload } from '../gen/nodekeep/v1/file_pb'
import { Button } from '../ui/action'
import { bytes, count, duration, listOf, part } from '../ui/format'
import { useNotice } from '../ui/notice-context'
import { Note } from '../ui/parts'
import { type At, isSame } from './file-path'
import { type Batch, doneOf, sizeOf, uploads, useUploads } from './uploads'

/** Whether somebody has to do something before it goes on. */
const isStuck = ({ state }: Batch) => state === 'asking' || state === 'stopped'

/** What has to be decided about the files that this page adds, and those that somebody has begun to add to this folder. */
export function StuckUploads({ at, begun, again }: { at: At; begun: Upload[]; again: (upload: Upload) => void }) {
  const batches = useUploads()
  const sent = new Set(batches.filter((batch) => isSame(batch.at, at)).flatMap(({ files }) => files.map(({ name }) => name)))
  return (
    <>
      {batches.filter(isStuck).map((batch) => (
        <BatchCard key={batch.id} batch={batch} away={!isSame(batch.at, at)} />
      ))}
      {begun
        .filter(({ name }) => !sent.has(name))
        .map((upload) => (
          <BegunCard key={upload.id} upload={upload} again={() => again(upload)} />
        ))}
    </>
  )
}

/** The files that are on their way, also to other folders. Without any, there is what stands in their place. */
export function LiveUploads({ at, children }: { at: At; children: ReactNode }) {
  const live = useUploads().filter((batch) => !isStuck(batch))
  if (live.length === 0) return children
  return live.map((batch) => <BatchCard key={batch.id} batch={batch} away={!isSame(batch.at, at)} />)
}

interface CardProps {
  title: string
  text: ReactNode
  /** How much is there, from 0 to 1. */
  value: number
  actions: ReactNode
}

function Card({ title, text, value, actions }: CardProps) {
  const percent = Math.round(Math.min(1, value) * 100)
  return (
    <div className="flex flex-wrap items-center gap-x-5 gap-y-3 py-1">
      <div className="min-w-0 flex-[3_1_240px]">
        <p className="font-medium break-all">{title}</p>
        <p className="type-sentence text-bone-2">{text}</p>
      </div>
      <div role="progressbar" aria-label={title} aria-valuenow={percent} aria-valuemin={0} aria-valuemax={100} className="bg-ground-3 h-1.5 flex-[4_1_160px] overflow-hidden rounded-xs">
        <div className="bg-ice h-full" style={{ width: `${percent}%` }} />
      </div>
      <div className="ml-auto flex gap-3">{actions}</div>
    </div>
  )
}

function BatchCard({ batch, away }: { batch: Batch; away: boolean }) {
  const { id, files, state, existing, problems, title } = batch
  const current = files[batch.current]
  const cancel = <Button word="Cancel" label={`Cancel ${files.length === 1 ? files[0]?.name : count(files.length, 'file')}`} onClick={() => uploads.cancel(id)} />
  const where = away ? ` It goes to ${title}.` : ''
  if (state === 'asking') {
    const [first] = existing
    return (
      <Note
        mark="look"
        title={existing.length === 1 ? `${first} exists already` : `${existing.length} of these files exist already`}
        action={
          <>
            <Button word="Replace" kind="filled" onClick={() => uploads.answer(id, true)} />
            <Button word="Keep both" onClick={() => uploads.answer(id, false)} />
            {cancel}
          </>
        }
      >
        {existing.length > 1 && `${some(existing)}. `}Nodekeep keeps {existing.length === 1 ? 'the replaced file' : 'the replaced files'} for 7 days.{where}
      </Note>
    )
  }
  if (state === 'stopped') {
    const left = files.length - batch.current
    return (
      <Note
        title={problems.length === 1 ? `${problems[0]?.chosen.name} is not there` : `${count(problems.length, 'file')} are not there`}
        action={
          <>
            <Button word="Try again" onClick={() => uploads.retry(id)} />
            {cancel}
          </>
        }
      >
        {[...new Set(problems.map(({ text }) => text))].slice(0, 3).join(' ')}
        {left > 0 && ` ${count(left, 'more file')} ${left === 1 ? 'waits' : 'wait'}.`}
        {where}
      </Note>
    )
  }
  const size = sizeOf(batch)
  const done = doneOf(batch)
  const left = batch.speed > 0 ? `, ${bytes(batch.speed)}/s, ${duration(((size - done) / batch.speed) * 1000)} left` : ''
  const texts = {
    sending: `${part(done, size)}${left}. Continues after a break.`,
    waiting: `${part(done, size)}. ${batch.reason} It goes on by itself.`,
    checking: 'All of it is there. The node checks it.',
  }
  const name = files.length === 1 ? files[0]?.name : `${batch.current + 1} of ${count(files.length, 'file')}: ${current?.name ?? ''}`
  return <Card title={name ?? ''} text={texts[state] + where} value={size > 0 ? done / size : 0} actions={cancel} />
}

/** A file that somebody has begun to add, and that no page sends right now. */
function BegunCard({ upload, again }: { upload: Upload; again: () => void }) {
  const notice = useNotice()
  const cancel = useMutation({ mutationFn: () => api.cancelUpload({ id: upload.id }), onError: (error) => notice(messageOf(error)) })
  return (
    <Card
      title={upload.name}
      text={`${part(upload.doneBytes, upload.sizeBytes)} are there. Choose the same file again to go on.`}
      value={upload.sizeBytes > 0n ? Number(upload.doneBytes) / Number(upload.sizeBytes) : 0}
      actions={
        <>
          <Button word="Continue" label={`Continue ${upload.name}`} kind="outlined" onClick={again} />
          <Button word="Cancel" label={`Cancel ${upload.name}`} disabled={cancel.isPending} onClick={() => cancel.mutate()} />
        </>
      }
    />
  )
}

const some = (names: string[]) => listOf(names.length > 3 ? [...names.slice(0, 3), `${names.length - 3} more`] : names)
