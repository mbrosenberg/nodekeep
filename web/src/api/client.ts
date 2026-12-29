import type { components } from './types'

type Schemas = components['schemas']

export type AppStatus = Schemas['AppStatus']
export type AppStatusEvent = Schemas['AppStatusEvent']
export type AuditEvent = Schemas['AuditEvent']
export type Container = Schemas['Container']
export type ContainerList = Schemas['ContainerList']
export type CurrentUser = Schemas['CurrentUser']
export type DemoRole = Schemas['DemoRoleRequest']['role']
export type HostStatus = Schemas['HostStatus']
export type Launcher = Schemas['Launcher']
export type LauncherTile = Schemas['LauncherTile']
export type LogLine = Schemas['LogLine']
export type Run = Schemas['Run']

/** Responses of the GET endpoints, by path without parameters. */
interface Resources {
  '/api/v1/me': CurrentUser
  '/api/v1/launcher': Launcher
  '/api/v1/admin/host': HostStatus
  '/api/v1/admin/containers': ContainerList
  '/api/v1/admin/runs': Schemas['RunList']
  '/api/v1/admin/audit': Schemas['AuditEventList']
}

type WithQuery<Path extends string> = Path | `${Path}?${string}`

export type ResourcePath = WithQuery<keyof Resources> | WithQuery<`/api/v1/admin/containers/${string}/logs`>

export type Resource<Path extends string> = Path extends WithQuery<infer Base extends keyof Resources>
  ? Resources[Base]
  : Path extends WithQuery<`/api/v1/admin/containers/${string}/logs`>
    ? Schemas['ContainerLogs']
    : never

export class ApiError extends Error {
  readonly status: number

  constructor(status: number, message: string) {
    super(message)
    this.name = 'ApiError'
    this.status = status
  }
}

/** Text to show when loading a resource failed. */
export function errorMessage(cause: unknown): string {
  return cause instanceof ApiError ? cause.message : 'The response could not be read.'
}

/** Dispatched on `window` when a request finds that the session has ended. */
export const SESSION_ENDED = 'nodekeep:session-ended'

async function request(path: string, init?: RequestInit): Promise<Response> {
  let response: Response
  try {
    response = await fetch(path, { ...init, credentials: 'same-origin' })
  } catch (cause) {
    if (init?.signal?.aborted) throw cause
    throw new ApiError(0, 'Nodekeep cannot be reached.')
  }
  if (response.ok) return response
  if (response.status === 401) window.dispatchEvent(new Event(SESSION_ENDED))

  const problem = (await response.json().catch(() => null)) as Partial<Schemas['ProblemDetails']> | null
  throw new ApiError(response.status, problem?.detail ?? problem?.title ?? `Request failed (${response.status}).`)
}

/**
 * Loads a resource. Set background for requests that no action of the user has
 * caused, so that a forgotten page does not keep its session alive.
 */
export async function get<Path extends ResourcePath>(path: Path, signal?: AbortSignal, background = false): Promise<Resource<Path>> {
  const response = await request(path, { signal, headers: background ? { 'Nodekeep-Background': '1' } : undefined })
  return (await response.json()) as Resource<Path>
}

export async function logout(): Promise<void> {
  await request('/api/v1/auth/logout', { method: 'POST' })
}

export async function setDemoRole(role: DemoRole): Promise<CurrentUser> {
  const body: Schemas['DemoRoleRequest'] = { role }
  const response = await request('/api/v1/demo/role', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
  return (await response.json()) as CurrentUser
}

export function isAdmin(user: CurrentUser): boolean {
  return user.roles.includes('admin')
}
