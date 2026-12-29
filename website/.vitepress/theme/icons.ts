/**
 * 站点自己的图标：24 格、1.75 线宽、圆头，每个带一颗标志里的橙色浮标（class="dot"）。
 * 页面里不用 emoji，也不用 ✓、→ 这类系统字形——每台机器画出来都不一样。
 */
export const ICONS = {
  person: '<circle cx="11" cy="8" r="3.75"/><path d="M4 19.5c.6-3.6 3.4-5.75 7-5.75 1.6 0 3 .4 4.2 1.1"/><circle class="dot" cx="18.5" cy="18.5" r="2.25"/>',
  panel:
    '<rect x="3.25" y="4.25" width="17.5" height="15.5" rx="3.5"/><path d="M7 9.5h10M7 14.5h10"/><circle class="dot" cx="14.25" cy="9.5" r="2.25"/><circle cx="9.5" cy="14.5" r="1.9" fill="var(--icon-paper)"/>',
  server:
    '<rect x="3.25" y="4" width="17.5" height="6.75" rx="2.25"/><rect x="3.25" y="13.25" width="17.5" height="6.75" rx="2.25"/><path d="M7 7.4h5M7 16.6h5"/><circle class="dot" cx="16.9" cy="16.6" r="1.75"/>',
  lifebuoy:
    '<circle cx="12" cy="12" r="8.75"/><circle cx="12" cy="12" r="3.75"/><path d="m5.9 5.9 3.4 3.4M14.7 14.7l3.4 3.4M18.1 5.9l-3.4 3.4M9.3 14.7l-3.4 3.4"/><circle class="dot" cx="12" cy="12" r="1.6"/>',
  key: '<circle cx="8.25" cy="12" r="4.75"/><path d="M13 12h7.75v3M17.25 12v2.25"/><circle class="dot" cx="8.25" cy="12" r="1.6"/>',
  terminal:
    '<rect x="3.25" y="4.25" width="17.5" height="15.5" rx="3.5"/><path d="m7.75 9 3.25 3-3.25 3"/><circle class="dot" cx="15.25" cy="15" r="1.75"/>',
  cloud:
    '<path d="M7.25 18.25a4 4 0 0 1-.5-7.97 5.5 5.5 0 0 1 10.6-.9 4.45 4.45 0 0 1-.6 8.87Z"/><circle class="dot" cx="12" cy="14" r="1.75"/>',
  database:
    '<ellipse cx="12" cy="6.25" rx="7.25" ry="2.75"/><path d="M4.75 6.25v11.5c0 1.5 3.25 2.75 7.25 2.75s7.25-1.25 7.25-2.75V6.25M4.75 12c0 1.5 3.25 2.75 7.25 2.75S19.25 13.5 19.25 12"/><circle class="dot" cx="15.5" cy="17.6" r="1.5"/>',
  bolt: '<path d="M13 3.5 5.75 13.25H11l-1 7.25 7.25-9.75H12Z"/><circle class="dot" cx="18.5" cy="18" r="1.9"/>',
  template:
    '<rect x="4.25" y="3.5" width="15.5" height="17" rx="3"/><path d="M8 8.25h8M8 12.25h5M8 16.25h3"/><circle class="dot" cx="15.5" cy="16" r="1.9"/>',
  branch:
    '<path d="M3.5 12h5M8.5 12c3 0 2.5-6.25 6.5-6.25M8.5 12H15M8.5 12c3 0 2.5 6.25 6.5 6.25"/><circle cx="17.75" cy="5.75" r="2"/><circle class="dot" cx="17.75" cy="12" r="2.1"/><circle cx="17.75" cy="18.25" r="2"/>',
  lock: '<rect x="4.75" y="10.5" width="14.5" height="9.75" rx="2.75"/><path d="M8.25 10.5V7.75a3.75 3.75 0 0 1 7.5 0v2.75"/><circle class="dot" cx="12" cy="15.4" r="1.75"/>',
  globe:
    '<circle cx="12" cy="12" r="8.75"/><path d="M3.5 12h17M12 3.25c2.6 2.4 3.9 5.3 3.9 8.75s-1.3 6.35-3.9 8.75M12 3.25C9.4 5.65 8.1 8.55 8.1 12s1.3 6.35 3.9 8.75"/><circle class="dot" cx="15.9" cy="12" r="1.75"/>',
  refresh:
    '<path d="M19.75 11.5a7.9 7.9 0 0 0-14.4-3.6M4.25 12.5a7.9 7.9 0 0 0 14.4 3.6M5.25 3.75v4.4h4.4M18.75 20.25v-4.4h-4.4"/><circle class="dot" cx="12" cy="12" r="1.75"/>',
  box: '<path d="m12 3.25 7.75 4.25v9L12 20.75 4.25 16.5v-9ZM4.5 7.75 12 12l7.5-4.25M12 12v8.5"/><circle class="dot" cx="15.75" cy="14" r="1.6"/>',
  chart: '<path d="M4 20h16M6.75 16v-4M12 16V7M17.25 16v-6.5"/><circle class="dot" cx="17.25" cy="5.5" r="1.9"/>',
  clock: '<circle cx="12" cy="12" r="8.75"/><path d="M12 7v5l3.25 2"/><circle class="dot" cx="15.6" cy="14.2" r="1.6"/>',
  stop: '<circle cx="12" cy="12" r="8.75"/><path d="M8 12h8"/>',
  // 行内小符号：没有浮标
  check: '<path d="m5 12.75 4.5 4.5L19 7.5"/>',
  next: '<path d="m9 5.5 6.5 6.5L9 18.5"/>',
  arrow: '<path d="M4 12h15.5M13.5 6l6 6-6 6"/>',
  more: '<circle cx="5.5" cy="12" r="1.9" fill="currentcolor" stroke="none"/><circle cx="12" cy="12" r="1.9" fill="currentcolor" stroke="none"/><circle cx="18.5" cy="12" r="1.9" fill="currentcolor" stroke="none"/>',
  close: '<path d="m6 6 12 12M18 6 6 18"/>',
  zoom: '<path d="M14 4h6v6M10 20H4v-6M20 4l-6.75 6.75M4 20l6.75-6.75"/>',
} as const;
export type IconName = keyof typeof ICONS;
