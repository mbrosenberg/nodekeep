import type { LinkProps } from '@tanstack/react-router'

export interface Tab {
  title: string
  link: LinkProps
}

/** The pages of the menu that have several parts. Each part has an address of its own. */
export const sections = {
  docker: {
    title: 'Docker',
    tabs: [
      { title: 'Images', link: { to: '/docker' } },
      { title: 'Volumes', link: { to: '/docker/volumes' } },
      { title: 'Not managed', link: { to: '/docker/unmanaged' } },
    ],
  },
  routing: {
    title: 'Routing',
    tabs: [
      { title: 'Addresses', link: { to: '/routing' } },
      { title: 'Domain and certificate', link: { to: '/routing/domain' } },
    ],
  },
  firewall: {
    title: 'Firewall',
    tabs: [
      { title: 'Rules', link: { to: '/firewall' } },
      { title: 'Blocked', link: { to: '/firewall/blocked' } },
    ],
  },
  secrets: {
    title: 'Secrets',
    tabs: [
      { title: 'Secrets', link: { to: '/secrets' } },
      { title: 'App access', link: { to: '/secrets/access' } },
      { title: 'Who read what', link: { to: '/secrets/reads' } },
      { title: 'Vault', link: { to: '/secrets/vault' } },
    ],
  },
  security: {
    title: 'Security',
    tabs: [
      { title: 'Overview', link: { to: '/security' } },
      { title: 'Patches', link: { to: '/security/patches' } },
      { title: 'CVEs', link: { to: '/security/cves' } },
      { title: 'Accepted CVEs', link: { to: '/security/accepted' } },
      { title: 'Hardening', link: { to: '/security/hardening' } },
    ],
  },
  automation: {
    title: 'Automation',
    tabs: [
      { title: 'Jobs', link: { to: '/automation' } },
      { title: 'Playbooks', link: { to: '/automation/playbooks' } },
    ],
  },
  nodes: {
    title: 'Nodes',
    tabs: [
      { title: 'Overview', link: { to: '/nodes' } },
      { title: 'System', link: { to: '/nodes/system' } },
      { title: 'Services', link: { to: '/nodes/services' } },
      { title: 'Storage', link: { to: '/nodes/storage' } },
      { title: 'Terminal', link: { to: '/nodes/terminal' } },
      { title: 'Log', link: { to: '/nodes/log' } },
    ],
  },
} satisfies Record<string, { title: string; tabs: Tab[] }>
