package adapters

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
)

// AnthropicStream 把 OpenAI 的流式 chunk 实时翻译成 Anthropic 的 SSE 事件序列。
type AnthropicStream struct {
	W     io.Writer
	Flush func()
	Model string
	MsgID string

	started       bool
	blockOpen     bool
	blockKind     string // thinking / text / tool
	blockIndex    int
	toolIndex     int
	promptTok     int64
	outputTok     int64
	cacheReadTok  int64
	cacheWriteTok int64
	stopReason    string
	finished      bool
}

func NewAnthropicStream(w io.Writer, flush func(), model, msgID string) *AnthropicStream {
	return &AnthropicStream{W: w, Flush: flush, Model: model, MsgID: msgID, blockIndex: -1}
}

func (s *AnthropicStream) event(name string, payload any) error {
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(s.W, "event: %s\ndata: %s\n\n", name, b); err != nil {
		return err
	}
	if s.Flush != nil {
		s.Flush()
	}
	return nil
}

// Handle 处理一条 OpenAI SSE 的 data 负载。
func (s *AnthropicStream) Handle(payload []byte) error {
	if !s.started {
		s.started = true
		if err := s.event("message_start", map[string]any{
			"type": "message_start",
			"message": map[string]any{
				"id": s.MsgID, "type": "message", "role": "assistant", "model": s.Model,
				"content": []any{}, "stop_reason": nil, "stop_sequence": nil,
				"usage": map[string]any{"input_tokens": 0, "output_tokens": 0},
			},
		}); err != nil {
			return err
		}
	}

	var chunk struct {
		ID      string `json:"id"`
		Model   string `json:"model"`
		Choices []struct {
			Delta struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
				ToolCalls        []struct {
					Index    int    `json:"index"`
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"delta"`
			FinishReason *string `json:"finish_reason"`
		} `json:"choices"`
		Usage *oaUsage `json:"usage"`
	}
	if err := json.Unmarshal(payload, &chunk); err != nil {
		return nil // 忽略坏块，别中断整条流
	}
	if chunk.Model != "" {
		s.Model = chunk.Model
	}
	if chunk.Usage != nil {
		s.promptTok = chunk.Usage.PromptTokens
		s.outputTok = chunk.Usage.CompletionTokens
		s.cacheReadTok = chunk.Usage.cached()
		s.cacheWriteTok = chunk.Usage.CacheCreationInputTokens
	}

	for _, ch := range chunk.Choices {
		if ch.Delta.ReasoningContent != "" {
			if err := s.openBlock("thinking"); err != nil {
				return err
			}
			if err := s.event("content_block_delta", map[string]any{
				"type": "content_block_delta", "index": s.blockIndex,
				"delta": map[string]any{"type": "thinking_delta", "thinking": ch.Delta.ReasoningContent},
			}); err != nil {
				return err
			}
		}
		if ch.Delta.Content != "" {
			if err := s.openBlock("text"); err != nil {
				return err
			}
			if err := s.event("content_block_delta", map[string]any{
				"type": "content_block_delta", "index": s.blockIndex,
				"delta": map[string]any{"type": "text_delta", "text": ch.Delta.Content},
			}); err != nil {
				return err
			}
		}
		for _, tc := range ch.Delta.ToolCalls {
			if s.blockKind != "tool" || s.toolIndex != tc.Index {
				if err := s.closeBlock(); err != nil {
					return err
				}
				s.blockKind = "tool"
				s.blockOpen = true
				s.toolIndex = tc.Index
				s.blockIndex++
				if err := s.event("content_block_start", map[string]any{
					"type": "content_block_start", "index": s.blockIndex,
					"content_block": map[string]any{
						"type": "tool_use", "id": tc.ID, "name": tc.Function.Name, "input": map[string]any{},
					},
				}); err != nil {
					return err
				}
			}
			if tc.Function.Arguments != "" {
				if err := s.event("content_block_delta", map[string]any{
					"type": "content_block_delta", "index": s.blockIndex,
					"delta": map[string]any{"type": "input_json_delta", "partial_json": tc.Function.Arguments},
				}); err != nil {
					return err
				}
			}
		}
		if ch.FinishReason != nil && *ch.FinishReason != "" {
			s.stopReason = anthStopReason(*ch.FinishReason)
		}
	}
	return nil
}

func (s *AnthropicStream) openBlock(kind string) error {
	if s.blockOpen && s.blockKind == kind {
		return nil
	}
	if err := s.closeBlock(); err != nil {
		return err
	}
	s.blockKind = kind
	s.blockOpen = true
	s.blockIndex++
	var cb map[string]any
	switch kind {
	case "thinking":
		cb = map[string]any{"type": "thinking", "thinking": "", "signature": ""}
	default:
		cb = map[string]any{"type": "text", "text": ""}
	}
	return s.event("content_block_start", map[string]any{
		"type": "content_block_start", "index": s.blockIndex, "content_block": cb,
	})
}

func (s *AnthropicStream) closeBlock() error {
	if !s.blockOpen {
		return nil
	}
	s.blockOpen = false
	return s.event("content_block_stop", map[string]any{
		"type": "content_block_stop", "index": s.blockIndex,
	})
}

// Finish 收尾：补齐 stop_reason / usage 并关闭。
func (s *AnthropicStream) Finish() error {
	if s.finished {
		return nil
	}
	s.finished = true
	if !s.started {
		if err := s.Handle([]byte(`{}`)); err != nil {
			return err
		}
	}
	if err := s.closeBlock(); err != nil {
		return err
	}
	stop := s.stopReason
	if stop == "" {
		stop = "end_turn"
	}
	if err := s.event("message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": stop, "stop_sequence": nil},
		"usage": anthUsageMap(&oaUsage{PromptTokens: s.promptTok, CompletionTokens: s.outputTok,
			CacheReadInputTokens: s.cacheReadTok, CacheCreationInputTokens: s.cacheWriteTok}),
	}); err != nil {
		return err
	}
	return s.event("message_stop", map[string]any{"type": "message_stop"})
}

func (s *AnthropicStream) Usage() (in, out int64) { return s.promptTok, s.outputTok }

// CacheUsage 返回缓存命中/写入的输入 token（账号池渠道用来计价与展示）。
func (s *AnthropicStream) CacheUsage() (read, write int64) { return s.cacheReadTok, s.cacheWriteTok }

// ParseChunkUsage 从单条 OpenAI chunk 里抽 usage（给计数兜底用）。
func ParseChunkUsage(payload []byte) (in, out int64, ok bool) {
	var probe struct {
		Usage *oaUsage `json:"usage"`
	}
	if err := json.Unmarshal(payload, &probe); err != nil || probe.Usage == nil {
		return 0, 0, false
	}
	return probe.Usage.PromptTokens, probe.Usage.CompletionTokens, true
}

var _ = strconv.Itoa
