import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { count, number } from '../ui/format'
import { type Area, strong } from './area'

const readsOf = (refused: number | undefined) =>
  refused === undefined ? 'Nobody knows who has read them, because the log of OpenBao cannot be read.' : refused === 0 ? 'No read was refused this week.' : `OpenBao has refused ${count(refused, 'read')} this week.`

export const secrets: Area = {
  title: 'Secrets',
  icon: 'key',
  link: { to: '/secrets' },
  look: ({ secrets: known }) => {
    if (!known) return
    const { secrets, unused, refusedReads, outdatedApps } = known
    return {
      sentence: [`${count(secrets, 'secret')}, ${unused === 0 ? 'all in use' : `${number(unused)} of them not in use`}.`],
      more: [readsOf(refusedReads)],
      states: outdatedApps.map(({ name, title }) => ({
        level: 'look',
        sentence: [strong(title), ' still runs with an old value.'],
        about: { kind: SubjectKind.WORKLOAD, name },
        action: { word: 'Restart', subject: title, change: { case: 'restart', value: { workload: name, container: '' } } },
      })),
    }
  },
  owns: () => false,
}
