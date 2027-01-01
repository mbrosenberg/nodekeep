import { VpnState } from '../gen/nodekeep/v1/vpn_pb'

/** What the state of the VPN is, in a sentence. */
export const vpnStates: Record<VpnState, string> = {
  [VpnState.UNSPECIFIED]: 'Nobody knows the state of the VPN.',
  [VpnState.MISSING]: 'The VPN is off.',
  [VpnState.BROKEN]: 'The VPN does not work.',
  [VpnState.SIGNED_OUT]: 'The VPN is signed out.',
  [VpnState.UNAPPROVED]: 'The VPN is not approved yet.',
  [VpnState.OFF]: 'The VPN is off.',
  [VpnState.CONNECTING]: 'The VPN is connecting.',
  [VpnState.ON]: 'The VPN is on.',
}
