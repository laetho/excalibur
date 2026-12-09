// Inline SVG icons for the shell, drawn in Excalidraw's stroked style so they
// match the canvas chrome. They inherit `currentColor` and are sized by CSS.
import type { SVGProps } from 'react'

type IconProps = SVGProps<SVGSVGElement>

function Icon({ children, ...props }: IconProps) {
  return (
    <svg
      viewBox="0 0 24 24"
      width="1em"
      height="1em"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.8}
      strokeLinecap="round"
      strokeLinejoin="round"
      {...props}
    >
      {children}
    </svg>
  )
}

export function SearchIcon(props: IconProps) {
  return (
    <Icon data-icon="search" {...props}>
      <circle cx="11" cy="11" r="7" />
      <line x1="21" y1="21" x2="16.65" y2="16.65" />
    </Icon>
  )
}

export function FolderIcon(props: IconProps) {
  return (
    <Icon data-icon="folder" {...props}>
      <path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z" />
    </Icon>
  )
}

export function CloudIcon(props: IconProps) {
  return (
    <Icon data-icon="cloud" {...props}>
      <path d="M7 18.5h10.5a4 4 0 0 0 .6-7.95A6 6 0 0 0 6.5 9.2 4.65 4.65 0 0 0 7 18.5z" />
    </Icon>
  )
}

export function RefreshIcon(props: IconProps) {
  return (
    <Icon data-icon="refresh" {...props}>
      <path d="M23 4v6h-6" />
      <path d="M1 20v-6h6" />
      <path d="M3.51 9a9 9 0 0 1 14.85-3.36L23 10M1 14l4.64 4.36A9 9 0 0 0 20.49 15" />
    </Icon>
  )
}

export function PlusIcon(props: IconProps) {
  return (
    <Icon data-icon="plus" {...props}>
      <line x1="12" y1="5" x2="12" y2="19" />
      <line x1="5" y1="12" x2="19" y2="12" />
    </Icon>
  )
}

export function CloseIcon(props: IconProps) {
  return (
    <Icon data-icon="close" {...props}>
      <line x1="18" y1="6" x2="6" y2="18" />
      <line x1="6" y1="6" x2="18" y2="18" />
    </Icon>
  )
}

export function AppearanceIcon(props: IconProps) {
  return (
    <Icon data-icon="appearance" {...props}>
      <circle cx="12" cy="12" r="9" />
      <path d="M12 3a9 9 0 0 0 0 18z" fill="currentColor" stroke="none" />
    </Icon>
  )
}

export function UsersIcon(props: IconProps) {
  return (
    <Icon data-icon="users" {...props}>
      <circle cx="9" cy="8" r="3.5" />
      <path d="M2.5 20a6.5 6.5 0 0 1 13 0" />
      <path d="M16 4.6a3.5 3.5 0 0 1 0 6.8" />
      <path d="M18.5 14.2A6.5 6.5 0 0 1 21.5 20" />
    </Icon>
  )
}

export function SparklesIcon(props: IconProps) {
  return (
    <Icon data-icon="sparkles" {...props}>
      <path d="M10 3.5l1.6 4.4L16 9.5l-4.4 1.6L10 15.5l-1.6-4.4L4 9.5l4.4-1.6z" />
      <path d="M18 14l.8 2.2L21 17l-2.2.8L18 20l-.8-2.2L15 17l2.2-.8z" />
    </Icon>
  )
}

export function InfoIcon(props: IconProps) {
  return (
    <Icon data-icon="info" {...props}>
      <circle cx="12" cy="12" r="9" />
      <line x1="12" y1="11" x2="12" y2="16.5" />
      <line x1="12" y1="7.5" x2="12" y2="7.5" />
    </Icon>
  )
}

export function MinusIcon(props: IconProps) {
  return (
    <Icon data-icon="minus" {...props}>
      <line x1="5" y1="12" x2="19" y2="12" />
    </Icon>
  )
}

export function ArrowUpIcon(props: IconProps) {
  return (
    <Icon data-icon="arrow-up" strokeWidth={2.2} {...props}>
      <line x1="12" y1="19" x2="12" y2="5" />
      <polyline points="6 11 12 5 18 11" />
    </Icon>
  )
}

export function ChevronDownIcon(props: IconProps) {
  return (
    <Icon data-icon="chevron-down" {...props}>
      <polyline points="6 9 12 15 18 9" />
    </Icon>
  )
}

/** A window with its sidebar marked off: the collapse/expand sidebar control. */
export function SidebarIcon(props: IconProps) {
  return (
    <Icon data-icon="sidebar" {...props}>
      <rect x="3" y="4" width="18" height="16" rx="3" />
      <line x1="9.5" y1="4" x2="9.5" y2="20" />
    </Icon>
  )
}

/** Two panes side by side: the Morgan le Fayl toggle in the sidebar. */
export function FilesIcon(props: IconProps) {
  return (
    <Icon data-icon="files" {...props}>
      <rect x="3" y="4" width="18" height="16" rx="2" />
      <line x1="12" y1="4" x2="12" y2="20" />
    </Icon>
  )
}

/** A 2×2 grid of cards: the grid view toggle. */
export function GridIcon(props: IconProps) {
  return (
    <Icon data-icon="grid" {...props}>
      <rect x="3" y="3" width="7" height="7" rx="1" />
      <rect x="14" y="3" width="7" height="7" rx="1" />
      <rect x="3" y="14" width="7" height="7" rx="1" />
      <rect x="14" y="14" width="7" height="7" rx="1" />
    </Icon>
  )
}

/** A bulleted list: the list view toggle. */
export function ListIcon(props: IconProps) {
  return (
    <Icon data-icon="list" {...props}>
      <line x1="9" y1="6" x2="21" y2="6" />
      <line x1="9" y1="12" x2="21" y2="12" />
      <line x1="9" y1="18" x2="21" y2="18" />
      <line x1="3" y1="6" x2="3.01" y2="6" />
      <line x1="3" y1="12" x2="3.01" y2="12" />
      <line x1="3" y1="18" x2="3.01" y2="18" />
    </Icon>
  )
}

/** A list with a right-hand column: the details toggle. */
export function DetailsIcon(props: IconProps) {
  return (
    <Icon data-icon="details" {...props}>
      <line x1="3" y1="6" x2="21" y2="6" />
      <line x1="3" y1="12" x2="21" y2="12" />
      <line x1="3" y1="18" x2="21" y2="18" />
      <line x1="14" y1="6" x2="14" y2="18" />
    </Icon>
  )
}

/** Two arrows swapping left and right: the swap-panes control. */
export function SwapIcon(props: IconProps) {
  return (
    <Icon data-icon="swap" {...props}>
      <path d="M16 3l4 4-4 4" />
      <path d="M20 7H7" />
      <path d="M8 21l-4-4 4-4" />
      <path d="M4 17h13" />
    </Icon>
  )
}

/** A folder with a plus: the add-folder action. */
export function FolderPlusIcon(props: IconProps) {
  return (
    <Icon data-icon="folder-plus" {...props}>
      <path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z" />
      <line x1="12" y1="11" x2="12" y2="17" />
      <line x1="9" y1="14" x2="15" y2="14" />
    </Icon>
  )
}

/** A plain document: the generic file icon. */
export function FileIcon(props: IconProps) {
  return (
    <Icon data-icon="file" {...props}>
      <path d="M14 3H7a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V8z" />
      <polyline points="14 3 14 8 19 8" />
    </Icon>
  )
}

/** An eye: the show-hidden toggle. */
export function EyeIcon(props: IconProps) {
  return (
    <Icon data-icon="eye" {...props}>
      <path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7-10-7-10-7z" />
      <circle cx="12" cy="12" r="3" />
    </Icon>
  )
}

/** Two overlapping frames: the Slides panel toggle. */
export function SlidesIcon(props: IconProps) {
  return (
    <Icon data-icon="slides" {...props}>
      <rect x="3" y="6" width="14" height="12" rx="2" />
      <path d="M7 4h11a2 2 0 0 1 2 2v11" />
      <circle cx="9" cy="11" r="1.6" />
      <path d="M5 18l5-4 3 2" />
    </Icon>
  )
}

/** Corner brackets around a frame: adjust a slide's bounding box. */
export function FrameIcon(props: IconProps) {
  return (
    <Icon data-icon="frame" {...props}>
      <path d="M8 3H5a2 2 0 0 0-2 2v3" />
      <path d="M16 3h3a2 2 0 0 1 2 2v3" />
      <path d="M21 16v3a2 2 0 0 1-2 2h-3" />
      <path d="M8 21H5a2 2 0 0 1-2-2v-3" />
      <rect x="9" y="9" width="6" height="6" rx="1" />
    </Icon>
  )
}

/** A play triangle: enter the presenter. */
export function PlayIcon(props: IconProps) {
  return (
    <Icon data-icon="play" {...props}>
      <path d="M7 5v14l11-7z" />
    </Icon>
  )
}

/** A stop square: leave the presenter. */
export function StopIcon(props: IconProps) {
  return (
    <Icon data-icon="stop" {...props}>
      <rect x="6" y="6" width="12" height="12" rx="2" />
    </Icon>
  )
}

/** A laser pointer: a dot with a widening beam, for the presenter's laser toggle. */
export function LaserIcon(props: IconProps) {
  return (
    <Icon data-icon="laser" {...props}>
      <circle cx="4.5" cy="12" r="2" fill="currentColor" stroke="none" />
      <path d="M7 12 L21 9 M7 12 L21 15" />
    </Icon>
  )
}

/**
 * The Excalibur mark (excalibur.svg) redrawn for small sizes: heavier strokes, and the finest details (grip
 * wrap, inner frame, crossguard gem) left out so it stays legible at 20–24px. Line art in `currentColor`
 * over the tile's own color, as in the app icon.
 */
export function LogoMark(props: IconProps) {
  return (
    <svg
      viewBox="270 0 660 990"
      width="1em"
      height="1em"
      fill="none"
      stroke="currentColor"
      strokeWidth={40}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
      {...props}
    >
      <circle cx="600" cy="70" r="46" />
      <path d="M574 118 L564 270 M626 118 L636 270" />
      <path d="M561 270 C514 294 453 291 414 260 C383 281 359 326 369 358 C409 319 482 301 538 321 C565 331 586 352 600 370 C614 352 635 331 662 321 C718 301 791 319 831 358 C841 326 817 281 786 260 C747 291 686 294 639 270" />
      <path d="M557 400 L560 344 M643 400 L640 344" />
      <rect x="310" y="401" width="580" height="350" rx="28" />
      <path d="M720 751 V724 Q720 709 735 709 H806 Q821 709 821 724 V751" />
      <rect x="292" y="751" width="616" height="40" rx="20" fill="currentColor" />
      <path d="M560 812 L560 876 Q560 885 565 895 L600 955 L635 895 Q640 885 640 876 L640 812" />
    </svg>
  )
}
