const paths = {
  activity: 'M3 12h4l3-8 4 16 3-8h4',
  app: 'M21 8 12 3 3 8v8l9 5 9-5zM3 8l9 5 9-5M12 13v8',
  apps: 'M4.8 3h3.9a1.8 1.8 0 0 1 1.8 1.8v3.9a1.8 1.8 0 0 1-1.8 1.8H4.8A1.8 1.8 0 0 1 3 8.700V4.800A1.800 1.800 0 0 1 4.800 3zM15.300 3h3.900A1.800 1.800 0 0 1 21 4.800v3.900a1.800 1.800 0 0 1-1.800 1.800h-3.900a1.800 1.800 0 0 1-1.800-1.800V4.800A1.800 1.800 0 0 1 15.300 3zM4.800 13.500h3.900a1.800 1.800 0 0 1 1.800 1.800v3.900A1.800 1.800 0 0 1 8.700 21H4.800A1.800 1.800 0 0 1 3 19.200v-3.900a1.800 1.800 0 0 1 1.800-1.800zM15.300 13.500h3.900a1.800 1.800 0 0 1 1.800 1.800v3.900a1.800 1.800 0 0 1-1.800 1.800h-3.900a1.800 1.800 0 0 1-1.800-1.800v-3.900a1.800 1.800 0 0 1 1.800-1.800z',
  automation: 'M13 2 4.500 13.500H11L10 22l8.500-11.500H12z',
  budget: 'M12 3a9 9 0 1 0 0 18 9 9 0 0 0 0-18zM12 3v9h9',
  chevron: 'm9 6 6 6-6 6',
  close: 'M6 6l12 12M18 6 6 18',
  cpu: 'M8 6h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H8a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2zM10 10h4v4h-4zM9 2.500V6M15 2.500V6M9 18v3.500M15 18v3.500M2.500 9H6M2.500 15H6M18 9h3.500M18 15h3.500',
  disk: 'M12 3c4.400 0 8 1.300 8 3s-3.600 3-8 3-8-1.300-8-3 3.600-3 8-3zM4 6v12c0 1.700 3.600 3 8 3s8-1.300 8-3V6M4 12c0 1.700 3.600 3 8 3s8-1.300 8-3',
  docs: 'M5 4h11a3 3 0 0 1 3 3v13H8a3 3 0 0 1-3-3zM5 17a3 3 0 0 1 3-3h11',
  external: 'M7 17 17 7M9 7h8v8',
  home: 'M3 10.500 12 3l9 7.500V20a1 1 0 0 1-1 1h-5v-6H9v6H4a1 1 0 0 1-1-1z',
  host: 'M5 4h14a2 2 0 0 1 2 2v3a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2zM5 13h14a2 2 0 0 1 2 2v3a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-3a2 2 0 0 1 2-2zM7 7.500h.01M7 16.500h.01M11 7.500h6M11 16.500h6',
  lock: 'M7 11h10a2 2 0 0 1 2 2v5.500a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V13a2 2 0 0 1 2-2zM8 11V8a4 4 0 0 1 8 0v3',
  memory: 'M5 6h14a2 2 0 0 1 2 2v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2zM7.500 9.500v3M12 9.500v3M16.500 9.500v3M6 16v3.500M10 16v3.500M14 16v3.500M18 16v3.500',
  notes: 'M6 3h9l4 4v14H6zM9 11h7M9 15h7M9 7h3',
  photos: 'M5.500 5h13A2.500 2.500 0 0 1 21 7.500v9a2.500 2.500 0 0 1-2.500 2.500h-13A2.500 2.500 0 0 1 3 16.500v-9A2.500 2.500 0 0 1 5.500 5zM8.500 8.400a1.600 1.600 0 1 0 0 3.200 1.600 1.600 0 0 0 0-3.200zM4 17l5-4 3 2.500 4-4 4 4',
  platform: 'm12 3 9 4.500-9 4.500-9-4.500zM3 12l9 4.500 9-4.500M3 16.500l9 4.500 9-4.500',
  recipes: 'M4 12h16a8 8 0 0 1-16 0zM9.500 8.500c0-1.800 1.200-1.800 1.200-3.500M14 8.500c0-1.800 1.200-1.800 1.200-3.500',
  search: 'M11 4a7 7 0 1 0 0 14 7 7 0 0 0 0-14zM20 20l-3.800-3.800',
  security: 'M12 3l8 3v6c0 4.600-3.200 8.200-8 9.200-4.800-1-8-4.600-8-9.200V6zM9 12l2.200 2.200L15.200 10',
  signOut: 'M14 4H6a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h8M10 12h11M17 8l4 4-4 4',
  swap: 'M4 8h15l-3.500-3.500M20 16H5l3.500 3.500',
} as const

export type IconName = keyof typeof paths

/** Returns the icon called name, or a generic one. Names can come from the API. */
function pathFor(name: string): string {
  return Object.hasOwn(paths, name) ? paths[name as IconName] : paths.app
}

export function Icon({ name, className = 'size-[18px]' }: { name: IconName | (string & {}); className?: string }) {
  return (
    <svg
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.75}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      className={`shrink-0 ${className}`}
    >
      <path d={pathFor(name)} />
    </svg>
  )
}
