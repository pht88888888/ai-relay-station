package api

import (
	"bytes"
	"mime/multipart"
	"testing"

	"relay/internal/app"
	"relay/internal/billing"
	"relay/internal/store"
)

func testImageForm(t *testing.T) ([]byte, string, []byte) {
	t.Helper()
	img := []byte("\x89PNG\r\n\x1a\nfake-image-bytes")
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("model", "gpt-image-2.6"); err != nil {
		t.Fatal(err)
	}
	if err := mw.WriteField("n", "2"); err != nil {
		t.Fatal(err)
	}
	if err := mw.WriteField("prompt", "把背景换成纯白"); err != nil {
		t.Fatal(err)
	}
	fw, err := mw.CreateFormFile("image", "ref.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fw.Write(img); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), mw.FormDataContentType(), img
}

func TestParseImageMultipart(t *testing.T) {
	body, ct, _ := testImageForm(t)
	model, n, err := parseImageMultipart(body, ct)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if model != "gpt-image-2.6" {
		t.Fatalf("model = %q", model)
	}
	if n != 2 {
		t.Fatalf("n = %d", n)
	}
}

func TestParseImageMultipartRejectsJSON(t *testing.T) {
	if _, _, err := parseImageMultipart([]byte(`{"model":"gpt-image-2.6"}`), "application/json"); err == nil {
		t.Fatal("JSON 请求体应当被拒绝，提示改用 multipart")
	}
}

func TestRewriteMultipartField(t *testing.T) {
	body, ct, img := testImageForm(t)
	out, outCT, ok := rewriteMultipartField(body, ct, "model", "upstream-image-model")
	if !ok {
		t.Fatal("rewrite 应成功")
	}
	model, n, err := parseImageMultipart(out, outCT)
	if err != nil {
		t.Fatalf("重新解析失败: %v", err)
	}
	if model != "upstream-image-model" {
		t.Fatalf("model 未替换: %q", model)
	}
	if n != 2 {
		t.Fatalf("n 丢失: %d", n)
	}
	if !bytes.Contains(out, img) {
		t.Fatal("图片文件内容丢失")
	}
}

func TestImageCountFromResponse(t *testing.T) {
	cases := []struct {
		body     string
		fallback int64
		want     int64
	}{
		{`{"data":[{"b64_json":"a"},{"b64_json":"b"}]}`, 0, 2},
		{`{"created":1}`, 0, 1},
		{`{"created":1}`, 3, 3},
	}
	for _, c := range cases {
		if got := imageCountFromResponse([]byte(c.body), c.fallback); got != c.want {
			t.Fatalf("imageCountFromResponse(%s,%d) = %d, want %d", c.body, c.fallback, got, c.want)
		}
	}
}

func TestSettleCostFailedRequestNotCharged(t *testing.T) {
	mr := &app.ModelRuntime{Model: &store.Model{Name: "gpt-image-2.6", PerRequestPrice: 0.1}}
	usage := billing.Usage{ImageCount: 1}
	if got := settleCost(mr, 1.0, usage, store.LogStatusSuccess); got != 100000 {
		t.Fatalf("成功请求应扣 $0.1，实际 %d µ$", got)
	}
	if got := settleCost(mr, 1.0, billing.Usage{}, store.LogStatusError); got != 0 {
		t.Fatalf("失败请求不应扣费，实际 %d µ$", got)
	}
}
