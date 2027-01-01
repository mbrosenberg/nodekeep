import { createStore, useStore } from '../store'

type Values = Record<string, string>

const nothing: Values = {}

/** What somebody has entered for the next check and the next run of a playbook, until they load the page again. */
const entered = createStore<Record<string, Values>>({})

/** The values for one version of a playbook. Another version can ask for others. */
export function useValuesFor(name: string, version: number): [Values, (values: Values) => void] {
  const key = `${name} ${version}`
  const values = useStore(entered, (all) => all[key] ?? nothing)
  return [values, (values) => entered.set({ ...entered.get(), [key]: values })]
}
