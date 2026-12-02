// 宿主已知线格式正文兜底提取的测试。
// 样例取自生产上游（Codex 网关）的真实 Responses 响应结构。

package protocol

import (
	"encoding/json"
	"testing"
)

// codexResponsesBody 还原生产故障响应：顶层无 output_text 字段，正文在
// output[].content[].text，reasoning 项排在 message 之前。
const codexResponsesBody = `{
  "id": "resp_test",
  "object": "response",
  "status": "completed",
  "model": "gpt-6.2-sol",
  "output": [
    {"type": "reasoning", "id": "rs_1", "summary": [{"type": "summary_text", "text": "分析商品图"}]},
    {"type": "message", "id": "msg_1", "role": "assistant", "status": "completed",
     "content": [{"type": "output_text", "text": "好的", "annotations": []}]}
  ],
  "usage": {"input_tokens": 10, "output_tokens": 5}
}`

func decodePayload(t *testing.T, body string) map[string]any {
	t.Helper()
	var payload map[string]any
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	return payload
}

func TestFallbackKnownWireTextResponses(t *testing.T) {
	payload := decodePayload(t, codexResponsesBody)
	if text := fallbackKnownWireText(payload); text != "好的" {
		t.Fatalf("responses fallback text = %q, want 好的", text)
	}
}

func TestFallbackKnownWireTextResponsesMessageOnly(t *testing.T) {
	payload := decodePayload(t, `{
	  "status": "completed",
	  "output": [
	    {"type": "message", "content": [
	      {"type": "output_text", "text": "第一段"},
	      {"type": "output_text", "text": "第二段"}
	    ]}
	  ]
	}`)
	if text := fallbackKnownWireText(payload); text != "第一段第二段" {
		t.Fatalf("text = %q", text)
	}
}

func TestFallbackKnownWireTextResponsesStringContent(t *testing.T) {
	payload := decodePayload(t, `{
	  "status": "completed",
	  "output": [{"type": "message", "content": "直排正文"}]
	}`)
	if text := fallbackKnownWireText(payload); text != "直排正文" {
		t.Fatalf("text = %q", text)
	}
}

func TestFallbackKnownWireTextIgnoresReasoningOnly(t *testing.T) {
	// 只有 reasoning 没有正文：不能把思考内容当正文返回。
	payload := decodePayload(t, `{
	  "status": "completed",
	  "output": [{"type": "reasoning", "summary": [{"type": "summary_text", "text": "只有思考"}]}]
	}`)
	if text := fallbackKnownWireText(payload); text != "" {
		t.Fatalf("reasoning-only text = %q, want empty", text)
	}
}

func TestFallbackKnownWireTextUnknownShape(t *testing.T) {
	payload := decodePayload(t, `{"result": "无关结构", "data": {"text": "嵌套但不匹配"}}`)
	if text := fallbackKnownWireText(payload); text != "" {
		t.Fatalf("unknown shape text = %q, want empty", text)
	}
}

func TestFallbackKnownWireTextChatCompletion(t *testing.T) {
	payload := decodePayload(t, `{
	  "choices": [{"message": {"role": "assistant", "content": "chat 正文"}}]
	}`)
	if text := fallbackKnownWireText(payload); text != "chat 正文" {
		t.Fatalf("chat text = %q", text)
	}
	blocks := decodePayload(t, `{
	  "choices": [{"message": {"content": [
	    {"type": "text", "text": "块一"},
	    {"type": "text", "text": "块二"}
	  ]}}]
	}`)
	if text := fallbackKnownWireText(blocks); text != "块一块二" {
		t.Fatalf("chat blocks text = %q", text)
	}
}

func TestFallbackKnownWireTextClaude(t *testing.T) {
	payload := decodePayload(t, `{
	  "content": [{"type": "text", "text": "claude 正文"}]
	}`)
	if text := fallbackKnownWireText(payload); text != "claude 正文" {
		t.Fatalf("claude text = %q", text)
	}
}

// 复现生产故障：manifest 只声明 output_text 顶层路径时，
// 标准 Responses 响应必须由兜底提取正文，任务收尾不再失败。
func TestManifestParseResponsesFallback(t *testing.T) {
	adapter := manifestAdapter{manifest: Manifest{
		Metadata:    Metadata{ID: "openai-responses"},
		Contributes: ManifestContributions{Providers: []ManifestProvider{{}}},
		Response: ManifestResponse{
			Status:         "succeeded",
			TextPaths:      []string{"output_text"},
			ReasoningPaths: []string{"reasoning.summary.0.text"},
		},
	}}
	result, err := adapter.ParseCreateWithRequest(t.Context(), GenerationRequest{}, []byte(codexResponsesBody))
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	if result.Status != StatusSucceeded {
		t.Fatalf("status = %v", result.Status)
	}
	if result.Result == nil {
		t.Fatal("result = nil, fallback did not run")
	}
	if result.Result.Text != "好的" {
		t.Fatalf("text = %q, want 好的", result.Result.Text)
	}
}

func TestParseResponsesResponseFallback(t *testing.T) {
	payload := decodePayload(t, codexResponsesBody)
	created, err := parseResponsesResponse(payload)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if created.Result == nil || created.Result.Text != "好的" {
		t.Fatalf("text = %#v, want 好的", created.Result)
	}
}
