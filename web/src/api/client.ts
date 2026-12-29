import type { components } from './types'

type Schemas = components['schemas']

export type AppStatus = Schemas['AppStatus']
export type AppStatusEvent = Schemas['AppStatusEvent']
export type AuditEvent = Schemas['AuditEvent']
export type Container = Schemas['Container']
export type ContainerList = Schemas['ContainerList']
export type CurrentUser = Schemas['CurrentUser']
export type DemoRole = Schemas['DemoRoleRequest']['role']
export type FieldDiff = Schemas['FieldDiff']
export type GitStatus = Schemas['GitStatus']
export type HostStatus = Schemas['HostStatus']
export type Launcher = Schemas['Launcher']
export type LauncherTile = Schemas['LauncherTile']
export type Run = Schemas['Run']
export type RunLogLine = Schemas['RunLogLine']
export type ServiceDiff = Schemas['ServiceDiff']
export type Stack = Schemas['Stack']

/** Responses of the GET endpoints, by path without parameters. */
interface Resources {
  '/api/v1/me': CurrentUser
  '/api/v1/launcher': Launcher
  '/api/v1/admin/host': HostStatus
  '/api/v1/admin/containers': ContainerList
  '/api/v1/admin/git': GitStatus
  '/api/v1/admin/stacks': Schemas['StackList']
  '/api/v1/admin/runs': Schemas['RunList']
  '/api/v1/admin/audit': Schemas['AuditEventList']
}

type WithQuery<Path extends string> = Path | `${Path}?${string}`

type ContainerLogsPath = WithQuery<`/api/v1/admin/containers/${string}/logs`>
type StackDiffPath = `/api/v1/admin/stacks/${string}/diff`
type RunLogsPath = WithQuery<`/api/v1/admin/runs/${string}/logs`>
type RunPath = `/api/v1/admin/runs/${string}`

export type ResourcePath = WithQuery<keyof Resources> | ContainerLogsPath | StackDiffPath | RunLogsPath | RunPath

export type Resource<Path extends string> = Path extends WithQuery<infer Base extends keyof Resources>
  ? Resources[Base]
  : Path extends ContainerLogsPath
    ? Schemas['ContainerLogs']
    : Path extends StackDiffPath
      ? Schemas['StackDiff']
      : Path extends RunLogsPath
        ? Schemas['RunLogs']
        : Path extends RunPath
          ? Run
          : never

export class ApiError extends Error {
  readonly status: number

  constructor(status: number, message: string) {
    super(message)
    this.name = 'ApiError'
    this.status = status
  }
}

/** Text to show when a request failed. */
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

async function post<T>(path: string, body?: unknown): Promise<T> {
  const response = await request(path, {
    method: 'POST',
    ...(body !== undefined && { headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) }),
  })
  return (await response.json()) as T
}

export function setDemoRole(role: DemoRole): Promise<CurrentUser> {
  return post('/api/v1/demo/role', { role } satisfies Schemas['DemoRoleRequest'])
}

/** Updates the configuration repository. Resolves when that is done, or takes long and goes on in the background. */
export function syncGit(): Promise<Schemas['GitSyncResult']> {
  return post('/api/v1/admin/git/sync')
}

/** Starts to apply a stack. Fails if commitSha is not the current commit. */
export function applyStack(name: string, commitSha: string): Promise<Run> {
  return post(`/api/v1/admin/stacks/${name}/apply`, { commit_sha: commitSha } satisfies Schemas['ApplyStackRequest'])
}

/** Starts to restart a container. */
export function restartContainer(id: string): Promise<Run> {
  return post(`/api/v1/admin/containers/${id}/restart`)
}

export function isAdmin(user: CurrentUser): boolean {
  return user.roles.includes('admin')
}
