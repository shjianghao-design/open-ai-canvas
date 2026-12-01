// 宿主已知线格式的正文兜底提取。
//
// 协议清单（manifest）用固定点分路径提取正文，而 OpenAI Responses 的正文在
// output[].content[].text 嵌套数组里：顶层没有 output_text 字段（那是 SDK 便捷
// 属性，不在原始 JSON 中），reasoning 项排在 message 之前且数量不定，固定索引
// 路径无法覆盖。当清单映射没有命中正文时，按宿主已知线格式的强特征结构兜底，
// 避免把已完成任务误判为“没有返回结果”。只识别数组 + type 判别字段的强特征，
// 不会把无关协议的同名字段误当正文；兜底只在清单自身提取为空时发生，只可能
// 把失败变成成功。

package protocol

import "strings"

// responsesWireNoTextOutput 是 Responses 输出项中确定不含正文的类型。
var responsesWireNoTextOutput = map[string]bool{
	"reasoning":             true,
	"tool_call":             true,
	"function_call":         true,
	"local_shell_call":      true,
	"web_search_call":       true,
	"file_search_call":      true,
	"computer_call":         true,
	"image_generation_call": true,
	"code_interpreter_call": true,
}

// fallbackKnownWireText 依次尝试 OpenAI Responses、Chat Completions 与
// Anthropic Messages 三种宿主已知线格式，返回拼接后的正文。
func fallbackKnownWireText(payload map[string]any) string {
	if text := responsesWireText(payload); text != "" {
		return text
	}
	if text := chatCompletionWireText(payload); text != "" {
		return text
	}
	return claudeWireText(payload)
}

// responsesWireText 提取 OpenAI Responses 的正文：
// output[] 中消息项的 content[].text（content 也兼容字符串形态）。
func responsesWireText(payload map[string]any) string {
	output, ok := payload["output"].([]any)
	if !ok {
		return ""
	}
	var builder strings.Builder
	for _, item := range output {
		message, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if responsesWireNoTextOutput[manifestString(message["type"])] {
			continue
		}
		appendWireContent(&builder, message["content"], []string{"output_text", "text"})
	}
	return strings.TrimSpace(builder.String())
}

// chatCompletionWireText 提取 Chat Completions 的正文：
// choices[].message.content，字符串或内容块数组（type=text）。
func chatCompletionWireText(payload map[string]any) string {
	choices, ok := payload["choices"].([]any)
	if !ok {
		return ""
	}
	var builder strings.Builder
	for _, item := range choices {
		choice, ok := item.(map[string]any)
		if !ok {
			continue
		}
		message, _ := choice["message"].(map[string]any)
		if message == nil {
			continue
		}
		appendWireContent(&builder, message["content"], []string{"text"})
	}
	return strings.TrimSpace(builder.String())
}

// claudeWireText 提取 Anthropic Messages 的正文：content[].text（type=text）。
func claudeWireText(payload map[string]any) string {
	content, ok := payload["content"].([]any)
	if !ok {
		return ""
	}
	var builder strings.Builder
	for _, block := range content {
		part, ok := block.(map[string]any)
		if !ok || manifestString(part["type"]) != "text" {
			continue
		}
		builder.WriteString(manifestString(part["text"]))
	}
	return strings.TrimSpace(builder.String())
}

// appendWireContent 处理消息正文字段：字符串直接追加；数组按允许的内容块类型追加。
// 无 type 判别字段但带 text 的块按 text 处理，兼容省略 type 的网关实现。
func appendWireContent(builder *strings.Builder, content any, allowedTypes []string) {
	switch typed := content.(type) {
	case string:
		builder.WriteString(typed)
	case []any:
		for _, block := range typed {
			part, ok := block.(map[string]any)
			if !ok {
				continue
			}
			blockType := manifestString(part["type"])
			recognized := false
			for _, allowed := range allowedTypes {
				if blockType == allowed {
					recognized = true
					break
				}
			}
			if !recognized && blockType != "" {
				continue
			}
			if text, exists := part["text"].(string); exists && text != "" {
				builder.WriteString(text)
			}
		}
	}
}
