import { useEffect, useState } from 'react'
import { api } from '../api'
import type { Secret } from '../gen/nodekeep/v1/secret_pb'
import { useNotice } from '../ui/notice-context'
import { start, useTell } from '../ui/propose'
import { waitFor } from '../watch-run'

/** How long a value stays on the screen. */
export const shownFor = 30_000

/** Gets the value of a secret. The history keeps who has asked for it. */
async function fetchValue({ path, name }: Secret) {
  const { run } = await start({ change: { change: { case: 'showSecret', value: { path, name } } } })
  await waitFor(run.id, ({ hasResult }) => hasResult)
  return (await api.getRunResult({ runId: run.id })).value
}

/** The value of a version of a secret, for as long as somebody needs to read it. Nothing else keeps it. */
export function useSecretValue(secret: Secret, version: number | undefined) {
  // Another version has another value, so nothing of this is true for it.
  const [known, setKnown] = useState<{ value: string; version?: number }>()
  const [copied, setCopied] = useState<{ version?: number }>()
  const value = known?.version === version ? known?.value : undefined
  const [isPending, setPending] = useState(false)
  const tell = useTell()
  const notice = useNotice()
  const show = (value: string) => setKnown({ value, version })
  const hide = () => setKnown(undefined)

  useEffect(() => {
    if (!known) return
    const timer = setTimeout(() => setKnown(undefined), shownFor)
    return () => clearTimeout(timer)
  }, [known])

  const get = async (then: (value: string) => void | Promise<void>) => {
    setPending(true)
    try {
      await then(value ?? (await fetchValue(secret)))
    } catch (error) {
      tell(error)
    } finally {
      setPending(false)
    }
  }
  const copy = () =>
    get(async (value) => {
      try {
        await navigator.clipboard.writeText(value)
        setCopied({ version })
      } catch {
        show(value)
        notice('The browser does not allow it. Select the value instead.')
      }
    })
  return { value, isPending, isCopied: copied !== undefined && copied.version === version, show: () => get(show), hide, copy }
}
