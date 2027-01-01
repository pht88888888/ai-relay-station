package api

import (
	"strings"
	"testing"

	"relay/internal/app"
	"relay/internal/store"
)

// 图片模型（kind=image）在对话接口上要提前拦下并给中文引导，别把上游英文 400 透传。
func TestImageOnlyModel(t *testing.T) {
	snap := &app.Snapshot{Models: map[string]*app.ModelRuntime{
		"gpt-image-2.6":       {Model: &store.Model{Name: "gpt-image-2.6", Kind: "image"}},
		"deepseek-v4.1-flash": {Model: &store.Model{Name: "deepseek-v4.1-flash", Kind: "chat"}},
		"deepseek-ocr":        {Model: &store.Model{Name: "deepseek-ocr", Kind: "tool"}},
	}}
	if !imageOnlyModel(snap, "gpt-image-2.6") {
		t.Fatal("图片模型应判定为 image")
	}
	if imageOnlyModel(snap, "deepseek-v4.1-flash") {
		t.Fatal("对话模型不应判定为 image")
	}
	if imageOnlyModel(snap, "deepseek-ocr") {
		t.Fatal("工具能力不应判定为 image")
	}
	if imageOnlyModel(snap, "不存在的模型") {
		t.Fatal("未知模型不应判定为 image")
	}

	hint := imageOnlyHint("gpt-image-2.6", "/v1/chat/completions")
	for _, want := range []string{"gpt-image-2.6", "/v1/images/generations", "/v1/images/edits", "/v1/chat/completions"} {
		if !strings.Contains(hint, want) {
			t.Fatalf("提示文案缺少 %q：%s", want, hint)
		}
	}
}
