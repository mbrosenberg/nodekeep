import type { CrashReport } from '../gen/nodekeep/v1/change_pb'
import type { ListSecretsResponse } from '../gen/nodekeep/v1/secret_pb'

type Report = Pick<CrashReport, 'reason' | 'hint' | 'workload' | 'missingVariable'>
type Secrets = { owners: Pick<ListSecretsResponse['owners'][number], 'path'>[]; secrets: Pick<ListSecretsResponse['secrets'][number], 'path' | 'name'>[] }

export const secretsOf = (crash: Pick<Report, 'workload'>) => `apps/${crash.workload}`

/** The first report about a variable that its app does not have yet, and can get. */
export const nextMissing = <T extends Report>(crashes: T[], known?: Secrets) =>
  crashes.find((crash) => {
    const path = secretsOf(crash)
    return crash.missingVariable && known?.owners.some((owner) => owner.path === path) && !known.secrets.some((secret) => secret.path === path && secret.name === crash.missingVariable)
  })

/** What to do about a missing variable. next is the one that comes first, if the app does not have all of them. */
function hintOf(first: Report, next: Report | undefined, canRetry: boolean) {
  if (!canRetry) return 'Give it a value, use it in the Compose file, and make the change again.'
  if (!next) return 'Try again once it has a value.'
  return `Give ${next === first ? 'it' : next.missingVariable} a value, and try again.`
}

/** Why a run has failed: the first reason as a title, and all that it does not say. */
export function reasonOf(summary: string, crashes: Report[], next: Report | undefined, canRetry: boolean) {
  const [first] = crashes
  if (!first) return { title: 'This did not work', text: summary }
  // The summary begins with the reasons, and goes on with what could not be taken back.
  const rest = summary.replace(`${first.reason}.`, '').trim()
  const hint = first.missingVariable ? hintOf(first, next, canRetry) : first.hint
  return { title: first.reason, text: [hint, rest].filter(Boolean).join(' ') }
}
