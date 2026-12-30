import { useRouter } from '@tanstack/react-router'
import { useState } from 'react'

/** What somebody has changed in a form, by the name of each field. */
interface Changes {
  /** The entry of the history of this tab that the form belongs to. */
  index: number
  form: string
  fields: object
  /** The run that saves it. */
  run?: string
}

/** Only in memory, because forms hold passwords and tokens. */
let kept: Changes[] = []

const isOf = (index: number, form: string) => (changes: Changes) => changes.index === index && changes.form === form

export const changesOf = (index: number, form: string): object => kept.find(isOf(index, form))?.fields ?? {}

/** Keeps what somebody has changed. No run has saved that yet. */
export function keepChanges(index: number, form: string, fields: object) {
  const isThis = isOf(index, form)
  kept = [...kept.filter((changes) => !isThis(changes)), { index, form, fields: { ...changesOf(index, form), ...fields } }]
}

/** Says which run saves a form. */
function markSaved(index: number, form: string, run: string) {
  const isThis = isOf(index, form)
  kept = kept.map((changes) => (isThis(changes) ? { ...changes, run } : changes))
}

/** Forgets the forms of entries that nobody can go back to. */
export function forgetEntries(gone: (index: number) => boolean) {
  kept = kept.filter(({ index }) => !gone(index))
}

/** Forgets what a run has saved, so that the form begins with it. */
export function forgetSaved(run: string) {
  kept = kept.filter((changes) => changes.run !== run)
}

/**
 * The fields of a form, which begin with start. Whoever comes back to the form in the history of
 * the tab, for example after a run that has failed, finds what they have changed. A form that is
 * opened anew knows nothing of it.
 *
 * The name tells the forms of a page apart. It includes the version that the changes are for if
 * they make no sense for a newer one.
 */
export function useDraft<Fields extends object>(name: string, start: Fields) {
  const router = useRouter()
  const [index] = useState(() => router.history.location.state.__TSR_index)
  const [draft, setDraft] = useState<Fields>(() => ({ ...start, ...changesOf(index, name) }))
  return {
    draft,
    change: (fields: Partial<Fields>) => {
      keepChanges(index, name, fields)
      setDraft((draft) => ({ ...draft, ...fields }))
    },
    /** Says which run saves the form. Once it has succeeded, the changes are forgotten. */
    savedBy: (run: string) => markSaved(index, name, run),
  }
}
