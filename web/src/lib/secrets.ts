import type { SecretPath, SecretRender, SecretsStatus } from '../api/client'
import type { Status } from './containers'
import { useResource } from './useResource'

const REFRESH_MS = 30_000

/** State of OpenBao. Only administrators may request it. */
export function useSecretsStatus(version?: unknown) {
  return useResource('/api/v1/admin/secrets/status', REFRESH_MS, version)
}

/** Whether secrets can be listed and changed. The agent counts them only if it has access. */
export function secretsUsable(status: SecretsStatus): boolean {
  return status.secret_count !== null
}

/** State of OpenBao in a few words. */
export function openbaoState(status: SecretsStatus): Status {
  if (!status.configured) return { tone: 'muted', label: 'OpenBao is not set up' }
  if (!status.reachable) return { tone: 'fail', label: 'OpenBao unreachable' }
  if (!status.initialized) return { tone: 'warn', label: 'OpenBao not initialized' }
  if (status.sealed) return { tone: 'warn', label: 'OpenBao sealed' }
  // It answers, but does not give access to the secrets.
  if (!secretsUsable(status)) return { tone: 'warn', label: 'OpenBao needs attention' }
  return { tone: 'ok', label: 'OpenBao unsealed' }
}

export function secretCount(count: number): string {
  return count === 1 ? '1 secret' : `${count} secrets`
}

/** One line about OpenBao, for the launcher. */
export function summarizeSecrets(status: SecretsStatus): Status {
  const { tone, label } = openbaoState(status)
  return { tone, label: tone === 'ok' ? `${label} · ${secretCount(status.secret_count ?? 0)}` : label }
}

function versionName(number: number | null): string {
  return number === null ? 'unknown' : `v${number}`
}

/** The version that OpenBao holds next to the one that the containers were started with, such as "v5 saved · v4 running" or "v2 synced". */
export function renderVersions({ saved_version: saved, running_version: running }: Pick<SecretRender, 'saved_version' | 'running_version'>): string {
  if (running === null) return saved === null ? 'Version unknown' : `${versionName(saved)} saved · not rendered yet`
  return saved === running ? `${versionName(saved)} synced` : `${versionName(saved)} saved · ${versionName(running)} running`
}

// The rules of the package internal/secrets, whose tests compare the patterns.
const SEGMENT = /^[a-z0-9][a-z0-9_-]{0,63}$/
const KEY = /^[A-Z][A-Z0-9_]{0,127}$/
const MAX_KEYS = 64
const MAX_VALUE_BYTES = 16 * 1024
const MAX_TOTAL_BYTES = 48 * 1024

export interface Entry {
  key: string
  value: string
}

/** Why a secret cannot be stored, or undefined if it can. The text never contains a value. */
export function findProblem({ target, topic }: SecretPath, entries: Entry[]): string | undefined {
  if (!SEGMENT.test(target) || !SEGMENT.test(topic)) {
    return 'Name and topic consist of up to 64 lowercase letters, digits, hyphens, and underscores.'
  }
  if (entries.length === 0) return 'Add at least one key.'
  if (entries.length > MAX_KEYS) return `A secret can have up to ${MAX_KEYS} keys.`
  if (entries.some(({ key }) => !KEY.test(key))) return 'A key consists of up to 128 uppercase letters, digits, and underscores, and starts with a letter.'
  if (new Set(entries.map(({ key }) => key)).size < entries.length) return 'Each key can appear only once.'
  const empty = entries.find(({ value }) => value === '')
  if (empty) return `Enter a value for ${empty.key}, or remove the key.`
  const sizes = entries.map(({ value }) => new TextEncoder().encode(value).length)
  if (sizes.some((size) => size > MAX_VALUE_BYTES)) return 'A value can have up to 16 KiB.'
  if (sizes.reduce((sum, size) => sum + size, 0) > MAX_TOTAL_BYTES) return 'All values together can have up to 48 KiB.'
  return undefined
}
