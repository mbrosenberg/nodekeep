import { api, Topic, useCall } from '../api'

/** The state of the VPN, and its devices. Nobody tells when one of them comes or goes. */
export const useVpn = (every = 20) => useCall(['vpn'], (signal) => api.getVpn({}, { signal }), { topics: [Topic.NETWORK], every })
