import { type Device, Origin } from '../gen/nodekeep/v1/people_pb'
import { when } from '../ui/format'

export const origins: Record<Origin, { title: string; text: string }> = {
  [Origin.UNSPECIFIED]: { title: '', text: '' },
  [Origin.HOME]: { title: 'Home', text: 'at home' },
  [Origin.VPN]: { title: 'VPN', text: 'over the VPN' },
  [Origin.INTERNET]: { title: 'Internet', text: 'on the internet' },
  [Origin.TUNNEL]: { title: 'Tunnel', text: 'through a tunnel' },
}

export const nameOfDevice = ({ browser }: Device) => browser || 'A browser'

/** Returns for example "from 203.0.113.24 on the internet, today 07:58". */
export const signInOf = ({ address, origin, signInTime }: Device) => [address && `from ${address} ${origins[origin].text}`.trimEnd(), signInTime && when(signInTime)].filter(Boolean).join(', ')

/** Returns for example "Firefox on Windows, from 203.0.113.24 on the internet, today 07:58". */
export const describe = (device: Device) => [nameOfDevice(device), signInOf(device)].filter(Boolean).join(', ')
