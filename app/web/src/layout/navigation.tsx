const icons = {
  dashboard: 'M3 10V5a2 2 0 0 1 2-2h5v7H3Zm11-7h5a2 2 0 0 1 2 2v5h-7V3ZM3 14h7v7H5a2 2 0 0 1-2-2v-5Zm11 0h7v5a2 2 0 0 1-2 2h-5v-7Z',
  key: 'M15 3a6 6 0 0 0-5.3 8.8L3 18.5V21h3.5l2-2H11v-2l1.1-1.7A6 6 0 1 0 15 3Zm2 5h.01',
  chart: 'M4 5v15h16M8 15l4-5 4 2 4-6',
  wallet: 'M20 8V6a2 2 0 0 0-2-2H6a2 2 0 0 0 0 4h14a1 1 0 0 1 1 1v10a1 1 0 0 1-1 1H6a2 2 0 0 1-2-2V6m17 6h-5a2 2 0 0 0 0 4h5',
  route: 'M5 6h14M5 12h14M5 18h14M8 4v4m8 2v4m-6 2v4',
  layers: 'm12 3 9 5-9 5-9-5 9-5Zm-9 9 9 5 9-5M3 16l9 5 9-5',
  users: 'M16 20v-2a4 4 0 0 0-4-4H7a4 4 0 0 0-4 4v2M9.5 10a3.5 3.5 0 1 0 0-7 3.5 3.5 0 0 0 0 7M21 20v-2a4 4 0 0 0-3-3.9m-2-11a3.5 3.5 0 0 1 0 6.8',
  ticket: 'M4 6h16a1 1 0 0 1 1 1v3a2 2 0 0 0 0 4v3a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1v-3a2 2 0 0 0 0-4V7a1 1 0 0 1 1-1Zm10 0v2m0 3v2m0 3v2',
  logs: 'M8 10h8m-8 4h8m-8 4h5M5 3h10l4 4v14H5V3Z',
  image: 'M3 5a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2v14a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V5Zm6 4h.01M3 17l5-5 4 4 4-5 5 6',
  logout: 'm16 16 4-4-4-4m4 4H9m3 8H6a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2h6',
  more: 'M5 12h.01m6.99 0h.01m6.99 0h.01',
  chevron: 'm9 6 6 6-6 6',
  plaza: 'M4 5h16v4H4V5Zm0 6h7v8H4v-8Zm9 0h7v8h-7v-8Z',
  tag: 'M4 4h7l9 9-7 7-9-9V4Zm3.5 3.5h.01',
  bell: 'M18 15.5V10a6 6 0 1 0-12 0v5.5L4.5 18h15L18 15.5ZM9.6 20.2a2.6 2.6 0 0 0 4.8 0',
  pulse: 'M3 12h4l2.5-6 3.5 12 2.5-6H21',
  megaphone: 'M4 10v4a1 1 0 0 0 1 1h2l6 4V5L7 9H5a1 1 0 0 0-1 1Zm12.5-1.6a5 5 0 0 1 0 6.8',
} as const

export function Icon({ name, className = 'size-[18px]' }: { name: keyof typeof icons; className?: string }) {
  return <svg aria-hidden="true" viewBox="0 0 24 24" className={className} fill="none" stroke="currentColor" strokeWidth="1.65" strokeLinecap="round" strokeLinejoin="round"><path d={icons[name]} /></svg>
}

type NavItem = { to: string; label: string; icon: keyof typeof icons }
export const NAV: { group: string; adminOnly?: boolean; items: NavItem[] }[] = [
  { group: '概览', items: [
    { to: '/', label: '仪表盘', icon: 'dashboard' },
    { to: '/models', label: '模型广场', icon: 'plaza' },
  ] },
  { group: '我的账户', items: [
    { to: '/tokens', label: 'API 密钥', icon: 'key' },
    { to: '/usage', label: '用量明细', icon: 'chart' },
    { to: '/topup', label: '充值与兑换', icon: 'wallet' },
    { to: '/connectivity', label: '连通性', icon: 'pulse' },
  ] },
  { group: '站点管理', adminOnly: true, items: [
    { to: '/admin/finance', label: '财务总览', icon: 'wallet' },
    { to: '/admin/channels', label: '渠道', icon: 'route' },
    { to: '/admin/models', label: '模型定价', icon: 'layers' },
    { to: '/admin/groups', label: '分组与分类', icon: 'tag' },
    { to: '/admin/announcements', label: '通知公告', icon: 'megaphone' },
    { to: '/admin/users', label: '用户', icon: 'users' },
    { to: '/admin/topups', label: '充值审批', icon: 'wallet' },
    { to: '/admin/redemptions', label: '兑换码', icon: 'ticket' },
    { to: '/admin/logs', label: '全站日志', icon: 'logs' },
    { to: '/admin/insights', label: '统计分析', icon: 'chart' },
    { to: '/admin/health', label: '连通性', icon: 'pulse' },
  ] },
]
