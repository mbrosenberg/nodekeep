import { deepEqual, useRouter } from '@tanstack/react-router'
import { useState, useSyncExternalStore } from 'react'
import { holdPage } from '../newer'

/** What somebody has changed in a form. */
interface Changes {
  /** The entry of the history of this tab that the form belongs to. */
  index: number
  form: string
  /** The changed fields by their names, each with what it began with. */
  fields: Record<string, { value: unknown; start: unknown }>
  /** The run that saves it. */
  run?: string
}

/** Only in memory, because forms hold passwords and tokens. */
let kept: Changes[] = []

const listeners = new Set<() => void>()

function setKept(changes: Changes[]) {
  kept = changes
  holdPage('form', kept.some(({ fields }) => Object.keys(fields).length > 0))
  listeners.forEach((listener) => listener())
}

function subscribe(listener: () => void) {
  listeners.add(listener)
  return () => void listeners.delete(listener)
}

const isOf = (index: number, form: string) => (changes: Changes) => changes.index === index && changes.form === form

/**
 * The fields of a form with what somebody has changed. If something else has been saved for a
 * field since then, the field begins with that, so that nobody takes it back without seeing it.
 */
export function draftOf<Fields extends object>(index: number, form: string, start: Fields): Fields {
  const changed = Object.entries(kept.find(isOf(index, form))?.fields ?? {}).filter(([name, field]) => deepEqual(field.start, start[name as keyof Fields]))
  return { ...start, ...Object.fromEntries(changed.map(([name, { value }]) => [name, value])) }
}

/** Keeps what somebody has changed. No run has saved that yet. */
export function keepChanges<Fields extends object>(index: number, form: string, start: Fields, changed: Partial<Fields>) {
  const isThis = isOf(index, form)
  const fields = Object.entries({
    ...kept.find(isThis)?.fields,
    ...Object.fromEntries(Object.entries(changed).map(([name, value]) => [name, { value, start: start[name as keyof Fields] }])),
  })
  setKept([
    ...kept.filter((changes) => !isThis(changes)),
    // Whoever changes a field back has changed nothing.
    { index, form, fields: Object.fromEntries(fields.filter(([, { value, start }]) => !deepEqual(value, start))) },
  ])
}

/** Says which run saves a form. */
export function markSaved(index: number, form: string, run: string) {
  const isThis = isOf(index, form)
  setKept(kept.map((changes) => (isThis(changes) ? { ...changes, run } : changes)))
}

/** Says that another run tries again to save what a run has not. */
export function moveSaved(from: string, to: string) {
  setKept(kept.map((changes) => (changes.run === from ? { ...changes, run: to } : changes)))
}

/** Tells whether a form waits for a run that saves it. */
export const isSavedBy = (run: string) => kept.some((changes) => changes.run === run)

/** Forgets the forms of entries that nobody can go back to. */
export function forgetEntries(gone: (index: number) => boolean) {
  setKept(kept.filter(({ index }) => !gone(index)))
}

/** Forgets what a run has saved, so that the form begins with it. */
export function forgetSaved(run: string) {
  setKept(kept.filter((changes) => changes.run !== run))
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
  const [form, setForm] = useState(() => ({ index: router.history.location.state.__TSR_index, name, start }))
  const changes = useSyncExternalStore(subscribe, () => kept.find(isOf(form.index, form.name)))
  const isChanged = changes !== undefined && Object.keys(changes.fields).length > 0
  // New data must not change a form while somebody fills it in. A run that has saved it does.
  if (!isChanged && !deepEqual(form.start, start)) setForm({ ...form, start })
  return {
    draft: draftOf(form.index, form.name, form.start),
    change: (fields: Partial<Fields>) => keepChanges(form.index, form.name, form.start, fields),
    /** Says which run saves the form. Once it has succeeded, the changes are forgotten. */
    savedBy: (run: string) => markSaved(form.index, form.name, run),
  }
}
