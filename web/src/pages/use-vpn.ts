import { api, Topic, useCall } from '../api'

/** The state of the VPN, and its devices. Nobody tells when one of them comes or goes. */
export const useVpn = () => useCall(['vpn'], (signal) => api.getVpn({}, { signal }), { topics: [Topic.NETWORK], every: 20 })
