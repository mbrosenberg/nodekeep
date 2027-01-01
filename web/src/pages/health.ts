import type { LinkProps } from '@tanstack/react-router'
import { type HealthProblem, HealthProblemKind as Kind } from '../gen/nodekeep/v1/node_pb'
import { count, sum } from '../ui/format'
import type { MarkKind } from '../ui/mark'

interface Look {
  /** Says what is wrong in a few words. */
  short: (number: number) => string
  mark: Extract<MarkKind, 'wrong' | 'look'>
  link: LinkProps
}

const storage: LinkProps = { to: '/nodes/storage' }

export const looks: Record<Kind, Look> = {
  [Kind.UNSPECIFIED]: { short: (number) => count(number, 'problem'), mark: 'look', link: { to: '/nodes' } },
  [Kind.DISK_FAILS]: { short: (number) => count(number, 'disk fails', 'disks fail'), mark: 'wrong', link: storage },
  [Kind.DISK_MISSING]: { short: (number) => count(number, 'disk does not work', 'disks do not work'), mark: 'wrong', link: storage },
  [Kind.DISK_WEAK]: { short: (number) => count(number, 'weak disk'), mark: 'look', link: storage },
  [Kind.DISK_FULL]: { short: (number) => count(number, 'full disk'), mark: 'look', link: storage },
  [Kind.MEMORY]: { short: () => 'No memory left', mark: 'look', link: { to: '/apps' } },
  [Kind.HEAT]: { short: () => 'Too hot', mark: 'look', link: { to: '/apps' } },
  [Kind.POWER]: { short: () => 'Weak power', mark: 'look', link: { to: '/nodes' } },
  [Kind.SERVICES]: { short: (number) => count(number, 'service fails', 'services fail'), mark: 'look', link: { to: '/nodes/services' } },
}

/** Says in a few words how the hardware does. The problems come with the worst one first. */
export function hardware(problems: HealthProblem[]): { value: string; text: string; mark?: MarkKind; link: LinkProps } {
  const worst = problems[0]
  if (!worst) return { value: 'Good', text: 'Disks, memory, heat, power', link: { to: '/nodes' } }
  const same = problems.filter(({ kind }) => kind === worst.kind)
  const others = problems.length - same.length
  const { short, mark, link } = looks[worst.kind]
  // One problem can be about several services.
  const number = worst.kind === Kind.SERVICES ? sum(same.map(({ subjects }) => subjects.length)) : same.length
  return { value: short(number), text: others === 0 ? 'Everything else is good' : `And ${count(others, 'other problem')}`, mark, link }
}
