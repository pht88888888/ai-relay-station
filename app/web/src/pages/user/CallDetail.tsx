import { fmtClock, fmtDuration, fmtNum, fmtTime, fmtUSD, type LogRow } from '../../lib/api'
import { Badge, Button, CopyButton, Modal } from '../../components/ui'
import { DetailGrid, DetailItem } from '../../components/WorkspaceList'

// 缓存占比：OpenAI 系 prompt_tokens 已含缓存；Anthropic 系 input_tokens 不含。
// 用「缓存 token 是否超过 input」判断口径，两种都能算对。
function cacheRatio(prompt: number, cr: number, cw: number): string {
  const total = cr + cw > prompt ? prompt + cr + cw : prompt
  if (!total) return '—'
  return `${((cr / total) * 100).toFixed(1)}%`
}

/** 生成速度：输出 token / 正文生成耗时（总耗时 - 首字）。 */
function outputSpeed(r: { completion_tokens: number; duration_ms: number; first_token_ms: number }) {
  const genMs = r.duration_ms - r.first_token_ms
  if (!r.completion_tokens || genMs <= 0) return '—'
  const tps = r.completion_tokens / (genMs / 1000)
  return `${tps >= 100 ? Math.round(tps) : tps.toFixed(1)} tok/s`
}

/** 移动端详情：分组/模型打头，用量、耗时、请求三段，缓存单独列出。 */
export default function CallDetail({
  row,
  group,
  close,
}: {
  row: LogRow | null
  group: string
  close: () => void
}) {
  return (
    <Modal open={!!row} onClose={close} title="调用详情" width="max-w-md" footer={<>{row?.request_id && <CopyButton text={row.request_id} label="复制请求 ID" />}<Button onClick={close}>关闭</Button></>}>
      {row ? (
        <div className="space-y-4">
          <div className="min-w-0">
            <div className="flex min-w-0 items-center gap-1.5">
              <span className="truncate text-[15px] font-semibold text-strong">{group}</span>
              <Badge tone={row.status === 1 ? 'success' : 'danger'}>
                {row.status === 1 ? '成功' : '失败'}
              </Badge>
            </div>
            <div className="mt-0.5 flex items-center gap-2 text-[11.5px] text-fog-500">
              <span className="truncate font-mono">{row.model || '未知模型'}</span>
              <span className="shrink-0">{row.is_stream ? '流式' : '普通'}</span>
              <b className="tnum ml-auto shrink-0 text-[13px] font-semibold text-strong">
                {fmtUSD(row.cost, 4)}
              </b>
            </div>
          </div>

          <div>
            <div className="mb-1.5 text-[11px] font-semibold text-fog-500">用量</div>
            <DetailGrid>
              <DetailItem label="输入 tokens">
                <span className="tnum">{fmtNum(row.prompt_tokens)}</span>
              </DetailItem>
              <DetailItem label="输出 tokens">
                <span className="tnum">{fmtNum(row.completion_tokens)}</span>
              </DetailItem>
              <DetailItem label="缓存命中">
                <span className="tnum">{fmtNum(row.cache_read_tokens ?? 0)}</span>
              </DetailItem>
              <DetailItem label="缓存写入">
                <span className="tnum">{fmtNum(row.cache_write_tokens ?? 0)}</span>
              </DetailItem>
              <DetailItem label="缓存占比">
                {cacheRatio(row.prompt_tokens, row.cache_read_tokens ?? 0, row.cache_write_tokens ?? 0)}
              </DetailItem>
              <DetailItem label="输出速度">
                <span className="tnum">{outputSpeed(row)}</span>
              </DetailItem>
            </DetailGrid>
          </div>

          <div>
            <div className="mb-1.5 text-[11px] font-semibold text-fog-500">耗时</div>
            <DetailGrid>
              <DetailItem label="首字延迟">
                <span className="tnum">{fmtDuration(row.first_token_ms)}</span>
              </DetailItem>
              <DetailItem label="总耗时">
                <span className="tnum">{fmtDuration(row.duration_ms)}</span>
              </DetailItem>
              <DetailItem label="开始时间">
                <span className="tnum">{fmtTime(row.created_at)}</span>
              </DetailItem>
              <DetailItem label="结束时间">
                <span className="tnum">{fmtClock(row.created_at + row.duration_ms / 1000)}</span>
              </DetailItem>
            </DetailGrid>
          </div>

          <div>
            <div className="mb-1.5 text-[11px] font-semibold text-fog-500">请求</div>
            <DetailGrid>
              <DetailItem label="用户">{row.username || `#${row.user_id}`}</DetailItem>
              <DetailItem label="令牌">{row.token_name || '—'}</DetailItem>
              <DetailItem label="渠道" wide>
                {row.channel_name || '—'}
              </DetailItem>
              <DetailItem label="端点" wide>
                <span className="break-all font-mono text-[11px]">{row.endpoint || '—'}</span>
              </DetailItem>
              <DetailItem label="请求 ID" wide>
                <span className="break-all font-mono text-[11px]">{row.request_id || '—'}</span>
              </DetailItem>
            </DetailGrid>
          </div>

          {row.status !== 1 ? (
            <div>
              <div className="mb-1 text-[11px] text-fog-500">错误信息</div>
              <pre className="max-h-52 overflow-auto whitespace-pre-wrap break-words rounded-xl border border-rose-400/25 bg-rose-400/[0.06] px-3 py-2 font-mono text-[12px] leading-5 text-rose-400">
                {row.error || '该请求未记录错误信息'}
              </pre>
            </div>
          ) : null}
        </div>
      ) : null}
    </Modal>
  )
}
