import { timestampMs } from '@bufbuild/protobuf/wkt'
import type { GetSecretResponse, Secret, SecretUse } from '../gen/nodekeep/v1/secret_pb'
import { asStart, count, dayInText, lately, listOf, nameOf } from '../ui/format'

export const isOfApp = ({ path }: Pick<Secret, 'path'>) => path.startsWith('apps/')

/** The name of the app that the secrets at a path belong to. */
export const appOf = (path: string) => path.replace(/^apps\//, '')

export const keyOfSecret = ({ path, name }: Pick<Secret, 'path' | 'name'>) => `${path}/${name}`

const playbooksOf = ({ playbooks }: Secret) => playbooks.map((name) => `the playbook ${name}`)

/** Names who gets a secret: containers, playbooks, and Nodekeep itself for what nobody else has. */
export function usersOf(secret: Secret) {
  const { containers } = secret
  return [...(containers.length > 0 || isOfApp(secret) ? containers : ['Nodekeep']), ...playbooksOf(secret)]
}

/** Says when somebody has read a secret the last time, and who. */
export function lastRead({ path, containers, readTime, readBy }: Secret) {
  if (!readTime) return isOfApp({ path }) || containers.length > 0 ? 'never' : 'When Nodekeep needs it'
  return `${lately(readTime)}${readBy && `, by ${nameOf(readBy)}`}`
}

/** What a change of a secret does to the containers that get it. */
export function afterChange(uses: SecretUse[]) {
  if (uses.length === 0) return ''
  return `A change restarts ${uses.length === 1 ? 'it' : uses.length === 2 ? 'both' : `all ${uses.length}`}.`
}

/** Says who reads a secret, and how often that was in the last time. */
export function readersOf(response: GetSecretResponse, now = Date.now()) {
  const { secret, asks } = response
  if (!secret) return ''
  const books = listOf(playbooksOf(secret))
  const runs = secret.playbooks.length === 1 ? 'when it runs' : 'when they run'
  if (isOfApp(secret) && !asks && secret.containers.length === 0 && books) return `${asStart(books)}, ${runs}.`
  return `${ownReadersOf(response, secret, now)}${books && ` Also ${books}, ${runs}.`}`
}

function ownReadersOf({ asks, reads, refusedReads, readStartTime }: GetSecretResponse, secret: Secret, now: number) {
  const refused = refusedReads > 0 ? `OpenBao has refused ${count(refusedReads, 'read')}` : ''
  const days = readStartTime ? Math.round((now - timestampMs(readStartTime)) / 86_400_000) : 0
  const span = !readStartTime ? '' : days >= 29 ? ' in 30 days' : ` since ${dayInText(readStartTime)}`
  // Without a time, there is no log to count in.
  const numbers = readStartTime && ` ${count(reads, 'read')}${span}, ${refused ? `and ${refusedReads} refused` : 'none refused'}.`
  if (!isOfApp(secret)) return secret.containers.length > 0 ? `${listOf(secret.containers)}, when it starts.` : 'Nodekeep, when it needs it.'
  if (asks) return `${secret.owner} asks OpenBao itself.${numbers ?? ''}`
  if (secret.containers.length === 0) return 'Nobody, because no container uses it.'
  return `${secret.owner}, when its containers start.${refused && ` ${refused} to it${span}.`}`
}
