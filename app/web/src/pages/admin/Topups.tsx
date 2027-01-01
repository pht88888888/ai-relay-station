import { useCallback, useEffect, useMemo, useState } from 'react'
import {
  Badge,
  Button,
  CopyButton,
  EmptyState,
  Field,
  Input,
  Modal,
  SkeletonRows,
  useToast,
} from '../../components/ui'
import { Notice, Segmented } from '../../components/ConsoleHeading'
import {
  C,
  DetailGrid,
  DetailItem,
  H,
  FilterBar,
  ListPanel,
  MobileList,
  MobileRow,
  Pager,
  TableHead,
  TableScroller,
  Workspace,
  WorkspaceHeader,
  useIsDesktop,
  usePagedList,
} from '../../components/WorkspaceList'
import { api, fmtTime, fmtUSD, type AdminTopupOrder } from '../../lib/api'

const errMsg = (e: unknown) => (e instanceof Error && e.message ? e.message : '操作失败，请稍后重试')

const methodLabel = (o: Pick<AdminTopupOrder, 'method'>) =>
  o.method === 'wxpay' ? '微信赞赏码' : o.method === 'alipay' ? '支付宝' : o.method

const yuan = (cents: number) => `¥${(cents / 100).toFixed(2)}`

type Tab = 'pending' | 'all'

export default function Topups() {
  const [rows, setRows] = useState<AdminTopupOrder[]>([])
  const [loading, setLoading] = useState(true)
  const [tab, setTab] = useState<Tab>('pending')
  const [selected, setSelected] = useState<AdminTopupOrder | null>(null)
  const [note, setNote] = useState('')
  const [busy, setBusy] = useState(false)
  const toast = useToast()
  const desktop = useIsDesktop()

  const load = useCallback(
    async (soft = false) => {
      if (!soft) setLoading(true)
      try {
        const r = await api.adminTopups()
        setRows(r.data)
      } catch (e) {
        toast('error', errMsg(e))
      } finally {
        setLoading(false)
      }
    },
    [toast],
  )

  useEffect(() => {
    void load()
  }, [load])

  const pending = useMemo(() => rows.filter((o) => o.status === 'pending'), [rows])
  const filtered = tab === 'pending' ? pending : rows
  const pager = usePagedList(filtered, 10)

  const stats = useMemo(() => {
    const pendingCents = pending.reduce((sum, o) => sum + o.cents, 0)
    return { pending: pending.length, pendingCents, paid: rows.length - pending.length }
  }, [pending, rows.length])

  const close = () => {
    if (busy) return
    setSelected(null)
    setNote('')
  }

  const openOrder = (o: AdminTopupOrder) => {
    setSelected(o)
    setNote('')
  }

  const approve = async () => {
    if (!selected || busy) return
    setBusy(true)
    try {
      const r = await api.approveTopup(selected.id, note.trim())
      toast(r.already_paid ? 'info' : 'success', r.already_paid ? '订单已经到账，无需重复入账' : '已确认到账并增加余额')
      setSelected(null)
      setNote('')
      await load(true)
    } catch (e) {
      toast('error', errMsg(e))
    } finally {
      setBusy(false)
    }
  }

  const modalFooter = selected?.status === 'pending' ? (
    <>
      <Button variant="ghost" size="sm" disabled={busy} onClick={close}>
        取消
      </Button>
      <Button size="sm" loading={busy} onClick={() => void approve()}>
        确认已收款并入账
      </Button>
    </>
  ) : (
    <Button variant="ghost" size="sm" onClick={close}>
      关闭
    </Button>
  )

  return (
    <Workspace>
      <WorkspaceHeader
        title="充值审批"
        desc="核实待支付订单已实际收款后，人工确认到账。"
        stats={[
          { label: '待审批', value: stats.pending, accent: stats.pending ? 'amber' : 'strong' },
          { label: '待审批金额', value: yuan(stats.pendingCents), hideOnMobile: true },
          { label: '已到账', value: stats.paid, hideOnMobile: true },
        ]}
        actions={
          <Button variant="outline" size="sm" loading={loading} onClick={() => void load(true)}>
            刷新
          </Button>
        }
      />
      <FilterBar>
        <Segmented<Tab>
          ariaLabel="充值订单状态"
          value={tab}
          onChange={(v) => {
            setTab(v)
            pager.resetPage()
          }}
          options={[
            { key: 'pending', label: `待审批${pending.length ? ` (${pending.length})` : ''}` },
            { key: 'all', label: '全部' },
          ]}
        />
        <span className="ml-auto hidden text-[11px] text-fog-500 sm:inline">点击订单查看详情；人工审批后立即入账</span>
      </FilterBar>
      <ListPanel title="充值订单" count={`${filtered.length} 单`} footer={
        <Pager
          page={pager.page}
          size={pager.size}
          total={pager.total}
          onChange={pager.setPage}
          onSize={pager.setSize}
        />
      }>
        {desktop ? (
          <TableScroller minWidth={1130}>
            <TableHead>
              <H>订单号</H>
              <H>用户</H>
              <H>金额</H>
              <H>支付方式</H>
              <H>状态</H>
              <H>创建时间</H>
              <H className="text-right">操作</H>
            </TableHead>
            <tbody>
              {loading ? (
                <SkeletonRows rows={8} cols={7} />
              ) : pager.rows.length === 0 ? (
                <tr>
                  <td colSpan={7}>
                    <EmptyState
                      title={tab === 'pending' ? '没有待审批订单' : '暂无充值订单'}
                      desc={tab === 'pending' ? '所有充值订单都已到账，或还没有新订单。' : '用户下单后会显示在这里。'}
                    />
                  </td>
                </tr>
              ) : (
                pager.rows.map((o) => (
                  <tr key={o.id}>
                    <C className="max-w-[300px]">
                      <div className="flex flex-wrap items-center gap-1.5">
                        <span className="font-mono text-[11px] text-fog-500">{o.id}</span>
                        <CopyButton text={o.id} label="复制" />
                      </div>
                    </C>
                    <C>
                      <div className="font-medium text-strong">{o.username}</div>
                      <div className="text-[10.5px] text-fog-500">#{o.user_id}</div>
                    </C>
                    <C className="tnum whitespace-nowrap">
                      <div className="font-medium text-strong">{yuan(o.cents)}</div>
                      <div className="text-[10.5px] text-fog-500">{fmtUSD(o.micros, 2)}</div>
                    </C>
                    <C>
                      <div>{methodLabel(o)}</div>
                      {o.pay_code ? <div className="mt-0.5 font-mono text-[10.5px] text-fog-500">{o.pay_code}</div> : null}
                    </C>
                    <C>
                      {o.status === 'paid' ? (
                        <div className="flex flex-col items-start gap-1">
                          <Badge tone="success">已到账</Badge>
                          <span className="text-[10.5px] text-fog-500">
                            {o.approved_by_username ? '人工审批' : '系统入账'}
                          </span>
                        </div>
                      ) : (
                        <Badge tone="warn">待审批</Badge>
                      )}
                    </C>
                    <C className="whitespace-nowrap text-[11px] text-fog-500">{fmtTime(o.created_at)}</C>
                    <C className="text-right">
                      <Button
                        size="sm"
                        variant={o.status === 'pending' ? 'primary' : 'outline'}
                        onClick={() => openOrder(o)}
                      >
                        {o.status === 'pending' ? '人工审批' : '详情'}
                      </Button>
                    </C>
                  </tr>
                ))
              )}
            </tbody>
          </TableScroller>
        ) : loading ? (
          <div className="p-5 text-center text-sm text-fog-500">加载中…</div>
        ) : filtered.length === 0 ? (
          <EmptyState
            title={tab === 'pending' ? '没有待审批订单' : '暂无充值订单'}
            desc={tab === 'pending' ? '所有充值订单都已到账，或还没有新订单。' : '用户下单后会显示在这里。'}
          />
        ) : (
          <MobileList>
            {pager.rows.map((o) => (
              <MobileRow
                key={o.id}
                title={<span className="font-mono text-[11.5px]">{o.id}</span>}
                badge={o.status === 'paid' ? <Badge tone="success">已到账</Badge> : <Badge tone="warn">待审批</Badge>}
                subtitle={`${o.username} · ${yuan(o.cents)} · ${methodLabel(o)}`}
                meta={
                  <>
                    {o.pay_code ? <span>短码 {o.pay_code}</span> : null}
                    <span>{fmtTime(o.created_at)}</span>
                  </>
                }
                right={o.status === 'pending' ? <span className="text-[11px] font-medium text-brand-400">审批</span> : null}
                onOpen={() => openOrder(o)}
              />
            ))}
          </MobileList>
        )}
      </ListPanel>

      <Modal
        open={selected !== null}
        onClose={close}
        title={selected?.status === 'pending' ? '人工审批充值订单' : '充值订单详情'}
        footer={modalFooter}
      >
        {selected ? (
          <>
            <DetailGrid>
              <DetailItem label="用户">
                <span className="font-medium">{selected.username}</span>{' '}
                <span className="text-[11px] text-fog-500">#{selected.user_id}</span>
              </DetailItem>
              <DetailItem label="金额">
                <span className="font-medium">{yuan(selected.cents)}</span>{' '}
                <span className="text-[11px] text-fog-500">到账 {fmtUSD(selected.micros, 2)}</span>
              </DetailItem>
              <DetailItem label="订单号" wide>
                <div className="flex flex-wrap items-center gap-1.5">
                  <code className="font-mono text-[11px] text-fog-400">{selected.id}</code>
                  <CopyButton text={selected.id} label="复制" />
                </div>
              </DetailItem>
              <DetailItem label="支付方式">{methodLabel(selected)}</DetailItem>
              <DetailItem label="付款短码">
                {selected.pay_code ? (
                  <div className="flex flex-wrap items-center gap-1.5">
                    <code className="font-mono text-[11px]">{selected.pay_code}</code>
                    <CopyButton text={selected.pay_code} label="复制短码" />
                  </div>
                ) : (
                  '—'
                )}
              </DetailItem>
              <DetailItem label="创建时间">{fmtTime(selected.created_at)}</DetailItem>
              <DetailItem label="状态">
                {selected.status === 'paid' ? (
                  <Badge tone="success">已到账</Badge>
                ) : (
                  <Badge tone="warn">待审批</Badge>
                )}
              </DetailItem>
              {selected.status === 'paid' ? (
                <>
                  <DetailItem label="到账时间">{fmtTime(selected.paid_at)}</DetailItem>
                  <DetailItem label="入账方式">
                    {selected.approved_by_username ? `人工审批 · ${selected.approved_by_username}` : '系统自动入账'}
                  </DetailItem>
                  <DetailItem label="收款单号" wide>
                    <code className="font-mono text-[11px] text-fog-400">{selected.trade_no || '—'}</code>
                  </DetailItem>
                  {selected.approved_by_username ? (
                    <DetailItem label="审批备注" wide>
                      {selected.approval_note || '—'}
                    </DetailItem>
                  ) : null}
                </>
              ) : null}
            </DetailGrid>

            {selected.status === 'pending' ? (
              <>
                <Notice tone="warn" className="mt-4">
                  请先在收款端核实这笔款项已经到账。确认后将立即给用户增加{' '}
                  <b className="text-strong">{fmtUSD(selected.micros, 2)}</b> 余额，订单标记为已到账；
                  重复点击不会重复入账。
                </Notice>
                <div className="mt-3">
                  <Field label="审批备注（可选）" hint="例如：微信已收款，付款人留言漏填短码">
                    <Input
                      value={note}
                      maxLength={200}
                      placeholder="填写核实到的收款信息或原因"
                      onChange={(e) => setNote(e.target.value)}
                    />
                  </Field>
                </div>
              </>
            ) : (
              <Notice tone="success" className="mt-4">
                该订单已经到账，无需再次审批。
              </Notice>
            )}
          </>
        ) : null}
      </Modal>
    </Workspace>
  )
}
