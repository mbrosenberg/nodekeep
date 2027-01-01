import { SubjectKind } from '../gen/nodekeep/v1/change_pb'
import { count } from '../ui/format'
import { type Area, namesOf, type State, strong } from './area'

const link = (id: string, name: string) => ({ word: 'Make passkey link', subject: `for ${name}`, change: { case: 'makePasskeyLink', value: { person: id } } }) as const

export const people: Area = {
  title: 'People',
  icon: 'person',
  link: { to: '/people' },
  tabs: [
    { title: 'People', link: { to: '/people' } },
    { title: 'Groups', link: { to: '/people/groups' } },
  ],
  look: ({ people: known }) => {
    if (!known) return
    const { people, groups, newDevices, withoutPasskey, withOnePasskey } = known
    const states: State[] = []
    const [device] = newDevices
    if (newDevices.length > 1) {
      states.push({ level: 'look', sentence: [strong(count(newDevices.length, 'new device')), ' have signed in.'], action: { word: 'Show', subject: 'the people', link: { to: '/people' } } })
    } else if (device?.person) {
      const { id, name, own } = device.person
      const title = device.browser || 'A browser'
      states.push({
        level: 'look',
        sentence: [own ? 'You have signed in from a new device, ' : `${name} has signed in from a new device, `, strong(title), '.'],
        about: { kind: SubjectKind.PERSON, name: id },
        action: { word: own ? 'That was me' : 'Accept', subject: title, change: { case: 'acceptDevice', value: { personId: id, deviceId: device.id } } },
      })
    }
    const [without, ...others] = withoutPasskey
    if (without) {
      states.push({
        level: 'look',
        sentence: [strong(namesOf(withoutPasskey.map(({ name }) => name), 'person', 'people')), ` ${others.length === 0 ? 'has' : 'have'} no passkey yet.`],
        action: others.length === 0 ? link(without.id, without.name) : { word: 'Show', subject: 'the people', link: { to: '/people' } },
      })
    }
    const mine = withOnePasskey.find(({ own }) => own)
    if (mine) states.push({ level: 'better', sentence: ['You have only one passkey. With a ', strong('second one'), ', you get in although you lose the first.'], action: link(mine.id, 'you') })
    return { sentence: [`${count(people, 'person', 'people')} in ${count(groups, 'group')}.`], more: ['Everyone has a passkey.'], states }
  },
  owns: () => false,
}
