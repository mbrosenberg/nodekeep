import type { GetDatabaseUpgradeResponse } from '../gen/nodekeep/v1/database_pb'

export interface UpgradeStep {
  title: string
  /** How long it has taken with a copy. */
  seconds?: number
  /** Whether the app goes on meanwhile. */
  runs?: boolean
}

/** What an update of a database does, in this order. Only a test that worked knows how long it takes. */
export function stepsOf({ appTitle, newer, backup, test }: GetDatabaseUpgradeResponse): UpgradeStep[] {
  const tried = test?.problem === '' ? test : undefined
  return [
    ...(backup ? [{ title: `Back up ${appTitle}`, runs: true }] : []),
    { title: `Stop ${appTitle}, write everything out`, seconds: tried?.writeSeconds },
    { title: `Start ${newer?.title ?? ''} with an empty volume and read it in`, seconds: tried?.readSeconds },
    { title: `Compare tables and rows, start ${appTitle}`, seconds: tried?.compareSeconds },
    { title: 'Keep the old data until you remove it', runs: true },
  ]
}
