// Icons are drawn on a grid of 24, with lines only.
const paths = {
  alert: (
    <>
      <path d="M12 4l9 16H3zM12 10v4M12 17h.01" />
    </>
  ),
  apps: (
    <>
      <rect x="4" y="4" width="7" height="7" rx="1.5" />
      <rect x="13" y="4" width="7" height="7" rx="1.5" />
      <rect x="4" y="13" width="7" height="7" rx="1.5" />
      <rect x="13" y="13" width="7" height="7" rx="1.5" />
    </>
  ),
  arrow: (
    <>
      <path d="M9 6l6 6-6 6" />
    </>
  ),
  automation: (
    <>
      <circle cx="6" cy="5" r="2" />
      <circle cx="6" cy="19" r="2" />
      <circle cx="18" cy="12" r="2" />
      <path d="M8 5c5 0 3 7 8 7M8 19c5 0 3-7 8-7" />
    </>
  ),
  backups: (
    <>
      <path d="M4 12a8 8 0 1 0 3-6.2" />
      <path d="M4 4v4h4" />
      <path d="M12 8v4l3 2" />
    </>
  ),
  check: (
    <>
      <path d="M5 12l5 5 9-10" />
    </>
  ),
  clock: (
    <>
      <circle cx="12" cy="12" r="8" />
      <path d="M12 8v4l3 2" />
    </>
  ),
  close: (
    <>
      <path d="M6 6l12 12M18 6L6 18" />
    </>
  ),
  down: (
    <>
      <path d="M12 4v11M7 11l5 5 5-5M5 20h14" />
    </>
  ),
  file: (
    <>
      <path d="M6 3h8l4 4v14H6zM14 3v4h4" />
    </>
  ),
  firewall: (
    <>
      <path d="M4 5h16v14H4zM4 10h16M4 14.500h16M10 5v5M15 10v4.500M9 14.500V19" />
    </>
  ),
  flow: (
    <>
      <circle cx="6" cy="6" r="2" />
      <circle cx="6" cy="18" r="2" />
      <circle cx="18" cy="12" r="2" />
      <path d="M8 6h3c3 0 2 6 5 6M8 18h3c3 0 2-6 5-6" />
    </>
  ),
  folder: (
    <>
      <path d="M3 6h6l2 2h10v11H3z" />
    </>
  ),
  github: (
    <>
      <path d="M7 4v12M7 16a2 2 0 1 0 0 4 2 2 0 0 0 0-4zM17 4a2 2 0 1 0 0 4 2 2 0 0 0 0-4zM17 8c0 5-10 3-10 8" />
    </>
  ),
  globe: (
    <>
      <circle cx="12" cy="12" r="8.5" />
      <path d="M3.5 12h17M12 3.500c3 3 3 14 0 17M12 3.500c-3 3-3 14 0 17" />
    </>
  ),
  history: (
    <>
      <path d="M5 6h14M5 12h14M5 18h9" />
    </>
  ),
  image: (
    <>
      <path d="M12 3l8 4.5v9L12 21l-8-4.5v-9zM4 7.500l8 4.5 8-4.500M12 12v9" />
    </>
  ),
  key: (
    <>
      <circle cx="8" cy="12" r="4" />
      <path d="M12 12h8M17 12v3" />
    </>
  ),
  layers: (
    <>
      <path d="M12 4l9 5-9 5-9-5zM3 14l9 5 9-5" />
    </>
  ),
  lock: (
    <>
      <rect x="6" y="11" width="12" height="9" rx="2" />
      <path d="M9 11V8a3 3 0 0 1 6 0v3" />
    </>
  ),
  more: (
    <>
      <circle cx="5.5" cy="12" r="1" />
      <circle cx="12" cy="12" r="1" />
      <circle cx="18.5" cy="12" r="1" />
    </>
  ),
  network: (
    <>
      <circle cx="12" cy="5" r="2" />
      <circle cx="5" cy="18" r="2" />
      <circle cx="19" cy="18" r="2" />
      <path d="M12 7v5M12 12l-6 4.500M12 12l6 4.5" />
    </>
  ),
  open: (
    <>
      <path d="M8 16L17 7M9 7h8v8" />
    </>
  ),
  overview: (
    <>
      <path d="M4 12h4l2-6 4 12 2-6h4" />
    </>
  ),
  pause: (
    <>
      <path d="M9 6v12M15 6v12" />
    </>
  ),
  play: (
    <>
      <path d="M8 5l11 7-11 7z" />
    </>
  ),
  plus: (
    <>
      <path d="M12 5v14M5 12h14" />
    </>
  ),
  power: (
    <>
      <path d="M12 3v9" />
      <path d="M7 6.5a8 8 0 1010 0" />
    </>
  ),
  restart: (
    <>
      <path d="M20 12a8 8 0 1 1-3-6.2" />
      <path d="M20 4v4h-4" />
    </>
  ),
  route: (
    <>
      <circle cx="6" cy="18" r="2" />
      <circle cx="18" cy="6" r="2" />
      <path d="M8 18h6a3 3 0 0 0 0-6h-4a3 3 0 0 1 0-6h6" />
    </>
  ),
  search: (
    <>
      <circle cx="11" cy="11" r="6" />
      <path d="M16 16l4 4" />
    </>
  ),
  security: (
    <>
      <path d="M12 3l7 3v5c0 5-3 8-7 10-4-2-7-5-7-10V6z" />
    </>
  ),
  server: (
    <>
      <rect x="4" y="5" width="16" height="6" rx="1.5" />
      <rect x="4" y="13" width="16" height="6" rx="1.5" />
      <path d="M8 8h.01M8 16h.01" />
    </>
  ),
  settings: (
    <>
      <path d="M5 8h8M17 8h2M5 16h2M11 16h8" />
      <circle cx="15" cy="8" r="2" />
      <circle cx="9" cy="16" r="2" />
    </>
  ),
  stop: (
    <>
      <rect x="6" y="6" width="12" height="12" rx="1.5" />
    </>
  ),
  terminal: (
    <>
      <path d="M5 7l5 5-5 5M12 18h7" />
    </>
  ),
  trash: (
    <>
      <path d="M5 7h14M10 7V4h4v3M7 7l1 13h8l1-13" />
    </>
  ),
  users: (
    <>
      <circle cx="9" cy="8" r="3" />
      <path d="M3.5 19c0-3.5 2.5-5.5 5.5-5.500s5.5 2 5.5 5.500M15.5 5.500a3 3 0 0 1 0 5M17 13.800c2 .7 3.5 2.5 3.5 5.2" />
    </>
  ),
  volume: (
    <>
      <ellipse cx="12" cy="6" rx="7" ry="3" />
      <path d="M5 6v12c0 1.7 3 3 7 3s7-1.3 7-3V6M5 12c0 1.7 3 3 7 3s7-1.3 7-3" />
    </>
  ),
}

export type IconName = keyof typeof paths

export function Icon({ name, size = 16, className = '' }: { name: IconName; size?: number; className?: string }) {
  return (
    <svg
      aria-hidden="true"
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinecap="round"
      strokeLinejoin="round"
      className={`flex-none ${className}`}
    >
      {paths[name]}
    </svg>
  )
}
