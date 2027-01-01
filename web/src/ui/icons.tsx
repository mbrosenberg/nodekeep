// Icons are drawn on a grid of 16, with square ends and corners. A kind of thing has one icon everywhere.
const paths = {
  apps: (
    <>
      <rect x="2.75" y="2.75" width="3.5" height="3.5" />
      <rect x="9.75" y="2.75" width="3.5" height="3.5" />
      <rect x="2.75" y="9.75" width="3.5" height="3.5" />
      <rect x="9.75" y="9.75" width="3.5" height="3.5" />
    </>
  ),
  archive: (
    <>
      <rect x="2.75" y="2.75" width="10.5" height="3" />
      <path d="M3.75 5.75v7.5h8.5v-7.5M6.5 9h3" />
    </>
  ),
  arrow: <path d="M2 8h11M9 4l4 4-4 4" />,
  bin: <path d="M2.5 4.5h11M6 4.5V2.75h4V4.5M4 4.5v8.75h8V4.5" />,
  box: (
    <>
      <rect x="2.75" y="4.75" width="10.5" height="7.5" />
      <path d="M2.75 7.5h10.5" />
    </>
  ),
  check: <path d="M3 8.5l3.25 3.25L13 5" />,
  chevron: <path d="M6 3.5L10.5 8 6 12.5" />,
  close: <path d="M3.5 3.5l9 9M12.5 3.5l-9 9" />,
  drum: (
    <>
      <ellipse cx="8" cy="4.25" rx="5.25" ry="1.75" />
      <path d="M2.75 4.25v7.5c0 1 2.35 1.75 5.25 1.75s5.25-.75 5.25-1.75v-7.5M2.75 8c0 1 2.35 1.75 5.25 1.75S13.25 9 13.25 8" />
    </>
  ),
  folder: <path d="M2.75 4.75h4l1 2h5.5v5.5H2.75z" />,
  gauge: <path d="M2 11.25h12M2.75 11.25a5.25 5.25 0 0 1 10.5 0M8 11.25l2.75-4.75" />,
  globe: (
    <>
      <circle cx="8" cy="8" r="5.25" />
      <ellipse cx="8" cy="8" rx="2.25" ry="5.25" />
      <path d="M2.75 8h10.5" />
    </>
  ),
  key: (
    <>
      <circle cx="5" cy="8" r="2.25" />
      <path d="M7.25 8H14M12 8v2.75" />
    </>
  ),
  layers: <path d="M8 2.5l5.5 2.75L8 8 2.5 5.25zM2.5 8L8 10.75 13.5 8M2.5 10.75L8 13.5l5.5-2.75" />,
  list: <path d="M6 4h8M6 8h8M6 12h8M2 4h1.5M2 8h1.5M2 12h1.5" />,
  mesh: (
    <>
      <circle cx="8" cy="4" r="1.75" />
      <circle cx="3.75" cy="12" r="1.75" />
      <circle cx="12.25" cy="12" r="1.75" />
      <path d="M7.25 5.75L4.5 10.25M8.75 5.75l2.75 4.5" />
    </>
  ),
  more: (
    <>
      <rect x="2" y="7" width="2" height="2" fill="currentColor" stroke="none" />
      <rect x="7" y="7" width="2" height="2" fill="currentColor" stroke="none" />
      <rect x="12" y="7" width="2" height="2" fill="currentColor" stroke="none" />
    </>
  ),
  out: <path d="M6.5 3.75H3.75v8.5h8.5V9.5M9 2.75h4.25V7M13.25 2.75l-5.5 5.5" />,
  page: (
    <>
      <rect x="3.75" y="2.75" width="8.5" height="10.5" />
      <path d="M6 6.25h4M6 9.25h4" />
    </>
  ),
  person: (
    <>
      <circle cx="8" cy="5" r="2.25" />
      <path d="M3.25 14v-3.25h9.5V14" />
    </>
  ),
  play: <path d="M5 3.5v9L12.5 8z" />,
  plus: <path d="M8 3v10M3 8h10" />,
  restart: <path d="M12.5 5.25A5.25 5.25 0 1 0 13.25 8M13.25 2v3.5h-3.5" />,
  route: (
    <>
      <rect x="2.75" y="9.75" width="3.5" height="3.5" />
      <rect x="9.75" y="2.75" width="3.5" height="3.5" />
      <path d="M6.25 11.5h5.25V6.25" />
    </>
  ),
  screen: (
    <>
      <rect x="2.75" y="3.25" width="10.5" height="7.5" />
      <path d="M5.5 13.25h5M8 10.75v2.5" />
    </>
  ),
  search: (
    <>
      <circle cx="7" cy="7" r="4.25" />
      <path d="M10.25 10.25l3.5 3.5" />
    </>
  ),
  shield: <path d="M3.25 3.25h9.5V8L8 13.25 3.25 8z" />,
  sliders: (
    <>
      <path d="M2 5h7M12 5h2M2 11h2M7 11h7" />
      <rect x="9.25" y="3.75" width="2.5" height="2.5" />
      <rect x="4.25" y="9.75" width="2.5" height="2.5" />
    </>
  ),
  steps: (
    <>
      <rect x="2.75" y="2.75" width="3.5" height="3.5" />
      <rect x="9.75" y="9.75" width="3.5" height="3.5" />
      <path d="M6.25 4.5h5.25v5.25" />
    </>
  ),
  stop: <rect x="4" y="4" width="8" height="8" />,
  units: (
    <>
      <rect x="2.75" y="3.25" width="10.5" height="3.5" />
      <rect x="2.75" y="9.25" width="10.5" height="3.5" />
      <path d="M4.5 5H6M4.5 11H6" />
    </>
  ),
  wall: (
    <>
      <rect x="2.75" y="3.25" width="10.5" height="9.5" />
      <path d="M2.75 6.5h10.5M2.75 9.5h10.5M8 3.25V6.5M5.25 6.5v3M10.75 6.5v3M8 9.5v3.25" />
    </>
  ),
}

export type IconName = keyof typeof paths

export function Icon({ name, size = 16, className = '' }: { name: IconName; size?: number; className?: string }) {
  return (
    <svg aria-hidden="true" width={size} height={size} viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth="1.5" className={`flex-none ${className}`}>
      {paths[name]}
    </svg>
  )
}
