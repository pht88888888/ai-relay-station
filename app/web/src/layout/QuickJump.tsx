import { useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { Modal, Input } from '../components/ui'
import { NAV, Icon } from './navigation'

const aliases: Record<string, string> = {
  '/tokens': '令牌 key token', '/usage': '消费 账单 请求 日志', '/models': '价格 模型列表',
  '/topup': '余额 钱包', '/admin/health': '上游 余额 充值', '/admin/topups': '充值 订单 审批 人工', '/': '首页 总览',
}

export default function QuickJump({ admin, mobile, close }: { admin: boolean; mobile: boolean; close: () => void }) {
  const navigate = useNavigate()
  const [q, setQ] = useState('')
  const [active, setActive] = useState(0)
  const items = NAV.filter(section => !section.adminOnly || admin)
    .flatMap(section => section.items.map(item => ({ ...item, group: section.group })))
    .filter(item => [item.group, item.label, item.to, aliases[item.to]].join(' ').toLowerCase().includes(q.trim().toLowerCase()))

  function go(to: string) {
    close()
    navigate(to)
  }
  return (
    <Modal open title="快速跳转" sheet={mobile} onClose={close}>
      <Input data-initial-focus role="combobox" aria-expanded aria-controls="jump-options"
        aria-activedescendant={items.length ? 'jump-' + active : undefined} aria-autocomplete="list"
        aria-label="搜索页面" placeholder="输入页面名称，如用量、模型…" value={q}
        onChange={e => {
          setQ(e.target.value)
          setActive(0)
          document.getElementById('jump-options')?.scrollTo(0, 0)
        }}
        onKeyDown={e => {
          if (e.nativeEvent.isComposing || !items.length) return
          if (e.key === 'Enter') {
            e.preventDefault()
            go(items[active].to)
          }
          if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
            e.preventDefault()
            const next = (active + (e.key === 'ArrowDown' ? 1 : -1) + items.length) % items.length
            setActive(next)
            document.getElementById('jump-' + next)?.scrollIntoView({ block: 'nearest' })
          }
        }} />
      <div role="listbox" aria-label="可访问页面" id="jump-options" className="mt-3 max-h-[44dvh] overflow-auto">
        {items.map((item, i) => (
          <button type="button" id={'jump-' + i} role="option" key={item.to} className="jump-item"
            tabIndex={-1} aria-selected={i === active} onMouseMove={() => setActive(i)} onClick={() => go(item.to)}>
            <Icon name={item.icon} />{item.label}<span>{item.group}</span>
          </button>
        ))}
      </div>
      {!items.length && <p role="status" className="py-6 text-center text-sm text-fog-500">没有匹配的页面，请换个关键词。</p>}
    </Modal>
  )
}
