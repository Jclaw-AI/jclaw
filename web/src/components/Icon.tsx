import React from 'react';
import Svg, {Path, Circle, Rect, Line} from 'react-native-svg';
export type IconName =
  | 'home'
  | 'chat'
  | 'doc'
  | 'bulb'
  | 'checkSquare'
  | 'apps'
  | 'menu2'
  | 'bolt'
  | 'menu'
  | 'compose'
  | 'message'
  | 'folder'
  | 'bell'
  | 'flask'
  | 'toolbox'
  | 'cube'
  | 'user'
  | 'sparkles'
  | 'plus'
  | 'phone'
  | 'search'
  | 'mic'
  | 'micOff'
  | 'volume'
  | 'monitor'
  | 'check'
  | 'chevronRight'
  | 'chevronLeft'
  | 'chevronDown'
  | 'chevronUp'
  | 'calendar'
  | 'clock'
  | 'play'
  | 'logout'
  | 'shield'
  | 'close'
  | 'paperclip'
  | 'camera'
  | 'video'
  | 'pencil'
  | 'globe'
  | 'arrowRight'
  | 'arrowUp'
  | 'table'
  | 'key'
  | 'trash'
  | 'download'
  | 'eye'
  | 'send'
  | 'upload'
  | 'externalLink'
  | 'inbox'
  | 'alertTriangle'
  | 'refresh'
  | 'megaphone'
  | 'sun'
  | 'questionCircle';
const PATHS: Record<IconName, React.ReactNode> = {
  questionCircle: (
    <Path d="M12 21a9 9 0 1 0 0-18 9 9 0 0 0 0 18ZM9.6 9.3a2.5 2.5 0 0 1 4.8.9c0 1.7-2.4 2.2-2.4 3.6M12 16.9v.1" />
  ),
  sun: (
    <Path d="M12 8a4 4 0 1 0 0 8 4 4 0 0 0 0-8ZM12 2v2.5M12 19.5V22M2 12h2.5M19.5 12H22M4.9 4.9l1.8 1.8M17.3 17.3l1.8 1.8M4.9 19.1l1.8-1.8M17.3 6.7l1.8-1.8" />
  ),
  megaphone: <Path d="M3 11.5 21 6v12L3 14.5v-3ZM7.5 15.5v3a2 2 0 0 0 4 0v-2" />,
  home: <Path d="M3 10.5 12 3l9 7.5M5 9.5V20h14V9.5" />,
  message: <Path d="M21 11.5a8.5 8.5 0 0 1-12.2 7.6L3 20.5l1.4-5A8.5 8.5 0 1 1 21 11.5Z" />,
  folder: (
    <Path d="M3 7a2 2 0 0 1 2-2h3.5l2 2.2H19a2 2 0 0 1 2 2V18a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z" />
  ),
  bell: <Path d="M6 8a6 6 0 0 1 12 0c0 7 3 9 3 9H3s3-2 3-9M10.3 21a2 2 0 0 0 3.4 0" />,
  flask: <Path d="M9 3h6M10 3v6L5.5 17.5A2 2 0 0 0 7.3 20.5h9.4a2 2 0 0 0 1.8-3L14 9V3" />,
  toolbox: (
    <Path d="M3 9h18v10a1.5 1.5 0 0 1-1.5 1.5h-15A1.5 1.5 0 0 1 3 19V9zM9 9V6a1.5 1.5 0 0 1 1.5-1.5h3A1.5 1.5 0 0 1 15 6v3M3 13.5h18" />
  ),
  cube: <Path d="M12 2.6 20.5 7v10L12 21.4 3.5 17V7L12 2.6zM3.5 7 12 11.5 20.5 7M12 11.5V21.4" />,
  user: (
    <>
      <Circle cx="12" cy="8" r="3.5" />
      <Path d="M5 20a7 7 0 0 1 14 0" />
    </>
  ),
  sparkles: <Path d="M12 3l1.8 5.2L19 10l-5.2 1.8L12 17l-1.8-5.2L5 10l5.2-1.8Z" />,
  bolt: <Path d="M13 3 5 13.5h6L10 21l8-10.5h-6L13 3Z" />,
  menu: <Path d="M4 7h16M4 12h16M4 17h10" />,
  chat: (
    <Path d="M12 4.5c4.7 0 8.5 3.1 8.5 7s-3.8 7-8.5 7c-1 0-2-.1-2.9-.4L4.5 19.5l1.2-3.3C4.3 14.9 3.5 13.3 3.5 11.5c0-3.9 3.8-7 8.5-7Z" />
  ),
  doc: (
    <Path d="M7 3.5h7.5l4.5 4.5v11a1.5 1.5 0 0 1-1.5 1.5h-10A1.5 1.5 0 0 1 6 19V5a1.5 1.5 0 0 1 1-1.5ZM14.5 3.5V8H19M9 12.5h6M9 16h4" />
  ),
  bulb: (
    <Path d="M9.5 18.5h5M10.5 21h3M12 3a6 6 0 0 0-3.7 10.7c.7.6 1.2 1.4 1.2 2.3v.5h5v-.5c0-.9.5-1.7 1.2-2.3A6 6 0 0 0 12 3Z" />
  ),
  checkSquare: (
    <Path d="M6 4h12a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2ZM8.5 12.3l2.4 2.4 4.8-5.2" />
  ),
  apps: (
    <Path d="M7 4a3 3 0 1 1 0 6 3 3 0 0 1 0-6ZM17 3.8l3.2 5.6h-6.4L17 3.8ZM4.5 14h5v5.5h-5zM17 14a3 3 0 1 1 0 6 3 3 0 0 1 0-6Z" />
  ),
  menu2: <Path d="M4 9h16M4 15h16" />,
  compose: <Path d="M12 20h8M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z" />,
  plus: <Path d="M12 5v14M5 12h14" />,
  phone: (
    <Path d="M5 4h3.5l1.5 4-2 1.5a11 11 0 0 0 5 5l1.5-2 4 1.5V19a2 2 0 0 1-2 2A16 16 0 0 1 3 6a2 2 0 0 1 2-2Z" />
  ),
  search: (
    <>
      <Circle cx="11" cy="11" r="6.5" />
      <Line x1="21" y1="21" x2="16" y2="16" />
    </>
  ),
  mic: <Path d="M12 3a3 3 0 0 0-3 3v5a3 3 0 0 0 6 0V6a3 3 0 0 0-3-3M5 11a7 7 0 0 0 14 0M12 18v3" />,
  micOff: (
    <>
      <Path d="M9 9v2a3 3 0 0 0 5.1 2.1M15 9V6a3 3 0 0 0-5.7-1.3M5 11a7 7 0 0 0 11.2 5.6M19 11a7 7 0 0 1-.7 3.1M12 18v3" />
      <Path d="M3 3l18 18" />
    </>
  ),
  volume: (
    <Path d="M4 9.5h3.5L12 5.5v13l-4.5-4H4v-5ZM15.5 9a4 4 0 0 1 0 6M18 6.5a7.5 7.5 0 0 1 0 11" />
  ),
  monitor: (
    <>
      <Rect x="3" y="4" width="18" height="13" rx="2" />
      <Path d="M8 21h8M12 17v4" />
    </>
  ),
  check: <Path d="M5 12.5 10 17 19 7" />,
  chevronRight: <Path d="M9 6l6 6-6 6" />,
  chevronLeft: <Path d="M15 6l-6 6 6 6" />,
  chevronDown: <Path d="M6 9l6 6 6-6" />,
  chevronUp: <Path d="M18 15l-6-6-6 6" />,
  calendar: (
    <>
      <Rect x="3.5" y="5" width="17" height="15" rx="2.5" />
      <Path d="M3.5 9.5h17M8 3v4M16 3v4" />
    </>
  ),
  clock: (
    <>
      <Circle cx="12" cy="12" r="8.5" />
      <Path d="M12 7.5V12l3 2" />
    </>
  ),
  play: <Path d="M8 5.5v13l11-6.5Z" />,
  logout: <Path d="M14 4h4a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2h-4M9 16l-4-4 4-4M5 12h11" />,
  shield: <Path d="M12 3l7 3v5c0 4.5-3 7.6-7 9-4-1.4-7-4.5-7-9V6Z" />,
  close: <Path d="M6 6l12 12M18 6 6 18" />,
  paperclip: (
    <Path d="M21 11.5 12.5 20a5 5 0 0 1-7-7l8-8a3.3 3.3 0 0 1 4.7 4.7l-8 8a1.7 1.7 0 0 1-2.4-2.4l7.3-7.3" />
  ),
  camera: (
    <>
      <Path d="M23 19a2 2 0 0 1-2 2H3a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h4l2-3h6l2 3h4a2 2 0 0 1 2 2z" />
      <Circle cx="12" cy="13" r="4" />
    </>
  ),
  video: (
    <>
      <Rect x="3" y="6" width="13" height="12" rx="2" />
      <Path d="m16 10 5-3v10l-5-3Z" />
    </>
  ),
  pencil: <Path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z" />,
  globe: (
    <>
      <Circle cx="12" cy="12" r="9" />
      <Path d="M3 12h18M12 3c2.5 2.5 2.5 15 0 18M12 3c-2.5 2.5-2.5 15 0 18" />
    </>
  ),
  arrowRight: <Path d="M5 12h14M13 6l6 6-6 6" />,
  arrowUp: <Path d="M12 5v14M5 12l7-7 7 7" />,
  table: (
    <>
      <Rect x="3.5" y="4.5" width="17" height="15" rx="2" />
      <Path d="M3.5 9.5h17M3.5 14.5h17M9 4.5v15M15 4.5v15" />
    </>
  ),
  key: (
    <>
      <Circle cx="8" cy="8" r="4.5" />
      <Path d="M11.2 11.2 20 20M16 16l2.5-2.5M14 14l2.5-2.5" />
    </>
  ),
  trash: (
    <Path d="M4 7h16M9.5 7V5a1.5 1.5 0 0 1 1.5-1.5h2A1.5 1.5 0 0 1 14.5 5v2M6 7l1 12a2 2 0 0 0 2 1.8h6a2 2 0 0 0 2-1.8l1-12M10 11v6M14 11v6" />
  ),
  download: <Path d="M12 3v12M7 10l5 5 5-5M4.5 20.5h15" />,
  eye: (
    <>
      <Path d="M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12Z" />
      <Circle cx="12" cy="12" r="3" />
    </>
  ),
  send: <Path d="M21 3 10.5 13.5M21 3l-6.5 18-4-8-8-4Z" />,
  upload: <Path d="M12 16V4M7 9l5-5 5 5M4.5 20.5h15" />,
  externalLink: (
    <Path d="M14 5h5v5M19 5l-8 8M18 13v5a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h5" />
  ),
  inbox: (
    <>
      <Path d="M4 4h16v13H4Z" />
      <Path d="M4 13h4l2 3h4l2-3h4" />
    </>
  ),
  alertTriangle: (
    <>
      <Path d="M10.3 3.7 2.6 18a2 2 0 0 0 1.8 3h15.2a2 2 0 0 0 1.8-3L13.7 3.7a2 2 0 0 0-3.4 0Z" />
      <Path d="M12 9v4M12 17h.01" />
    </>
  ),
  refresh: (
    <>
      <Path d="M20 6v5h-5" />
      <Path d="M4 18v-5h5" />
      <Path d="M6.1 9a7 7 0 0 1 11.7-2.6L20 11M4 13l2.2 4.6A7 7 0 0 0 17.9 15" />
    </>
  ),
};
export function Icon({
  name,
  size = 20,
  color = '#52525b',
  strokeWidth = 1.75,
}: {
  name: IconName;
  size?: number;
  color?: string;
  strokeWidth?: number;
}) {
  return (
    <Svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke={color}
      strokeWidth={strokeWidth}
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      {PATHS[name]}
    </Svg>
  );
}
