import { useCallback, useEffect, useState } from 'react'
import { api } from '../../lib/api'
import { Button, Badge, Modal, CopyButton, EmptyState } from '../../components/ui'
import { Segmented } from '../../components/ConsoleHeading'
import {
  ListPanel,
  MobileList,
  MobileRow,
  TableScroller,
  Td,
  Th,
  Workspace,
  useIsDesktop,
} from '../../components/WorkspaceList'

type DiagItem = { model: string; ok: boolean; status: number; latency_ms: number; error?: string }
type DiagResp = { group: string; total: number; ok: number; items: DiagItem[]; message?: string }
type Probe = { ms: number; ok: boolean }

const latTone = (ms: number) => (ms <= 400 ? 'text-[#0f9d68]' : ms <= 1200 ? 'text-[#c07a12]' : 'text-[#d43a5a]')
const latChip = (ms: number) =>
  ms <= 400 ? 'bg-[#e4f8ef] text-[#0f8f66]' : ms <= 1200 ? 'bg-[#fff2e2] text-[#a5611a]' : 'bg-[#ffe9ee] text-[#c02b4d]'

const TILE: Record<string, string> = {
  mint: 'text-[#0f8f66]',
  amber: 'text-[#a5611a]',
  rose: 'text-[#c02b4d]',
  brand: 'text-[#3d55b8]',
  slate: 'text-fog-300',
}

function Tile({ label, value, sub, tone }: { label: string; value: string; sub: string; tone: string }) {
  return (
    <div className="surface-card min-w-0 rounded-xl px-2.5 py-2 sm:px-3 sm:py-2.5">
      <div className="truncate text-[9.5px] font-medium uppercase tracking-[0.1em] text-fog-500 sm:text-[10.5px] sm:tracking-[0.14em]">
        {label}
      </div>
      <div className={`tnum mt-0.5 truncate text-[13.5px] font-semibold leading-5 sm:mt-1 sm:text-[17px] sm:leading-6 ${TILE[tone] ?? TILE.slate}`}>
        {value}
      </div>
      <div className="truncate text-[9.5px] text-fog-500 sm:text-[10.5px]">{sub}</div>
    </div>
  )
}

export default function Connectivity() {
  const desktop = useIsDesktop()
  const [probes, setProbes] = useState<Probe[]>([])
  const [probing, setProbing] = useState(true)
  const [diag, setDiag] = useState<DiagResp | null>(null)
  const [detail, setDetail] = useState<DiagItem | null>(null)
  const [testing, setTesting] = useState(false)
  const [err, setErr] = useState('')
  const [scope, setScope] = useState<'all' | 'fast'>('all')

  const runSite = useCallback(async () => {
    setProbing(true)
    const out: Probe[] = []
    for (let i = 0; i < 3; i++) {
      const t0 = performance.now()
      try {
        const r = await fetch('/api/site', { cache: 'no-store' })
        out.push({ ms: performance.now() - t0, ok: r.ok })
      } catch {
        out.push({ ms: performance.now() - t0, ok: false })
      }
      setProbes([...out])
    }
    setProbing(false)
  }, [])

  const runDiag = useCallback(async () => {
    setTesting(true)
    setErr('')
    try {
      const r = await api.userDiag()
      setDiag(r)
    } catch (e) {
      setErr(e instanceof Error ? e.message : '探测失败，请稍后再试')
    } finally {
      setTesting(false)
    }
  }, [])

  useEffect(() => {
    void runSite()
    void runDiag()
  }, [runSite, runDiag])

  const okProbes = probes.filter((p) => p.ok)
  const siteMs = okProbes.length ? Math.round(okProbes.reduce((a, p) => a + p.ms, 0) / okProbes.length) : 0
  const items = diag?.items ?? []
  const shown = scope === 'fast' ? items.filter((i) => i.ok) : items

  return (
    <Workspace>
      <section className="jl-intro glass-panel shrink-0 overflow-hidden rounded-2xl">
        <div className="flex flex-wrap items-center gap-x-2 gap-y-2 px-3 py-2 md:px-4 md:py-2.5">
          <h1 className="jl-caption shrink-0 whitespace-nowrap text-lg md:text-xl font-semibold tracking-tight text-strong">连通性自检</h1>
          <div className="no-scrollbar fade-x -mx-1 hidden md:flex items-center gap-2 overflow-x-auto whitespace-nowrap px-1 md:flex-wrap md:overflow-visible md:[mask-image:none]">
            <span className="flex items-center gap-1">
              <span
                className={`rounded-full px-1.5 py-[2px] text-[10px] font-medium ${
                  probing ? 'bg-[#eef1f8] text-[#5b6b8c]' : okProbes.length ? 'bg-[#e4f8ef] text-[#0f8f66]' : 'bg-[#ffe9ee] text-[#c02b4d]'
                }`}
              >
                本站
              </span>
              <b className={`tnum text-[12.5px] font-semibold ${siteMs ? latTone(siteMs) : 'text-fog-500'}`}>
                {probing ? '测速中…' : okProbes.length ? `${siteMs} ms` : '不可达'}
              </b>
            </span>
            {diag ? (
              <span className="flex items-center gap-1">
                <span className="rounded-full bg-[#e9eeff] px-1.5 py-[2px] text-[10px] font-medium text-[#3d55b8]">
                  可用模型
                </span>
                <b className="tnum text-[12.5px] font-semibold text-strong">
                  {diag.ok}/{diag.total}
                </b>
              </span>
            ) : null}
          </div>
          <div className="ml-auto flex items-center gap-1.5">
            <Button size="sm" variant="ghost" loading={probing} onClick={() => void runSite()}>
              重测本站
            </Button>
            <Button size="sm" variant="outline" loading={testing} onClick={() => void runDiag()}>
              测我的模型
            </Button>
          </div>
        </div>
        <div className="border-t border-ink-700/45 bg-white/35 px-3.5 py-2 text-[11px] leading-5 text-fog-500 md:px-4">
          本站测速显示浏览器到啾灵的延迟。模型探测显示服务器到上游的响应情况，不消耗你的 Token。
        </div>
      </section>

      <div className="grid shrink-0 grid-cols-3 gap-2">
        <Tile
          label="浏览器 → 本站"
          value={probing ? '测速中…' : okProbes.length ? `${siteMs} ms` : '不可达'}
          tone={probing ? 'slate' : okProbes.length ? (siteMs <= 400 ? 'mint' : siteMs <= 1200 ? 'amber' : 'rose') : 'rose'}
          sub={probes.length ? `已测 ${probes.length} 次 · ${okProbes.length} 次成功` : '正在测速'}
        />
        <Tile
          label="你的分组"
          value={diag?.group || '—'}
          tone="brand"
          sub={diag ? `可用模型 ${diag.ok}/${diag.total}` : '读取中'}
        />
        <Tile
          label="上游响应"
          value={testing ? '探测中…' : diag ? `${diag.ok}/${diag.total} 通` : '未测'}
          tone={!diag ? 'slate' : diag.ok === diag.total ? 'mint' : diag.ok > 0 ? 'amber' : 'rose'}
          sub={diag ? (diag.total === 0 ? '暂无模型' : diag.ok === diag.total ? '全部可用' : '部分模型异常') : '点「测我的模型」'}
        />
      </div>

      <ListPanel
        actions={
          <Segmented
            ariaLabel="筛选"
            value={scope}
            options={[
              { key: 'all', label: '全部' },
              { key: 'fast', label: '仅可用' },
            ]}
            onChange={(v) => setScope(v as 'all' | 'fast')}
          />
        }
        title="我的模型可用性"
        count={diag ? `${diag.ok}/${diag.total} 通` : undefined}
        desc={diag ? `分组：${diag.group}` : '点右上角「测我的模型」，会逐个探测你分组里的模型'}

      >
        {err ? (
          <div className="px-4 py-3 text-[12px] text-rose-400">{err}</div>
        ) : shown.length === 0 ? (
          <EmptyState title={testing ? '正在探测…' : scope === 'fast' ? '当前没有可用的模型' : '暂无探测结果'}
            action={!testing && <Button size="sm" onClick={() => void runDiag()}>重新探测</Button>} />
        ) : desktop ? (
          <TableScroller minWidth={640}>
            <thead className="sticky top-0 z-[1]">
              <tr>
                <Th>模型</Th>
                <Th>状态</Th>
                <Th>上游响应</Th>
                <Th align="right">HTTP</Th>
              </tr>
            </thead>
            <tbody>
              {shown.map((it) => (
                  <tr key={it.model} className="align-middle">
                    <Td>
                      <button type="button" className="font-mono text-[13px] font-semibold text-brand-400 hover:underline" onClick={() => setDetail(it)}>{it.model}</button>
                    </Td>
                    <Td>
                      {it.ok ? <Badge tone="success">可用</Badge> : <Badge tone="danger">失败</Badge>}
                    </Td>
                    <Td>
                      <span className={`tnum rounded-full px-2 py-[2px] text-[11px] font-medium ${latChip(it.latency_ms)}`}>
                        {it.latency_ms} ms
                      </span>
                    </Td>
                    <Td align="right">
                      <span className="tnum text-[11px] text-fog-500">{it.status || '—'}</span>
                    </Td>
                  </tr>
              ))}
            </tbody>
          </TableScroller>
        ) : (
          <MobileList>
            {shown.map((it) => (
              <MobileRow
                key={it.model}
                title={it.model}
                badge={it.ok ? <Badge tone="success">可用</Badge> : <Badge tone="danger">失败</Badge>}
                subtitle={
                  <span className="flex items-center gap-1.5">
                    <span className={`tnum rounded px-1.5 py-[1px] text-[10px] ${latChip(it.latency_ms)}`}>{it.latency_ms} ms</span>
                    <span className="truncate">{it.error || `HTTP ${it.status}`}</span>
                  </span>
                }
                onOpen={() => setDetail(it)}
              />
            ))}
          </MobileList>
        )}
      </ListPanel>
      <Modal open={!!detail} title="模型探测详情" onClose={() => setDetail(null)}>
        {detail && <div className="space-y-3 text-sm">
          <code className="block break-all">{detail.model}</code>
          <div className="flex flex-wrap items-center gap-3">
            <Badge tone={detail.ok ? 'success' : 'danger'}>{detail.ok ? '可用' : '失败'}</Badge>
            <span>HTTP {detail.status || '无响应'}</span><span>耗时 {detail.latency_ms} ms</span>
          </div>
          {detail.error && <p className="break-all text-rose-400">{detail.error}</p>}
          <CopyButton text={detail.model} label="复制模型名" />
        </div>}
      </Modal>
    </Workspace>
  )
}
