package usage

import (
	"strings"
	"testing"
)

func TestFromJSON(t *testing.T) {
	t.Run("OpenAI 风格 usage 与 details", func(t *testing.T) {
		body := `{
			"id": "chatcmpl-1",
			"usage": {
				"prompt_tokens": 31,
				"completion_tokens": 97,
				"total_tokens": 128,
				"prompt_tokens_details": {"cached_tokens": 5},
				"completion_tokens_details": {"reasoning_tokens": 46},
				"prompt_cache_hit_tokens": 7
			}
		}`

		got, ok := FromJSON([]byte(body))
		if !ok {
			t.Fatal("FromJSON() 应找到 usage")
		}
		want := Usage{
			PromptTokens:     31,
			CompletionTokens: 97,
			TotalTokens:      128,
			CachedTokens:     5,
			ReasoningTokens:  46,
		}
		if got != want {
			t.Fatalf("FromJSON() = %+v，期望 %+v", got, want)
		}
	})

	t.Run("DeepSeek 的 prompt_cache_hit_tokens 兜底", func(t *testing.T) {
		body := `{"usage":{"prompt_tokens":10,"completion_tokens":20,"total_tokens":30,"prompt_cache_hit_tokens":8}}`

		got, ok := FromJSON([]byte(body))
		if !ok {
			t.Fatal("FromJSON() 应找到 usage")
		}
		want := Usage{PromptTokens: 10, CompletionTokens: 20, TotalTokens: 30, CachedTokens: 8}
		if got != want {
			t.Fatalf("FromJSON() = %+v，期望 %+v", got, want)
		}
	})

	invalid := []struct {
		name string
		body string
	}{
		{name: "没有 usage 字段", body: `{"id":"chatcmpl-1","choices":[]}`},
		{name: "usage 为 null", body: `{"usage":null}`},
		{name: "非法 JSON", body: `{"usage":`},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if _, ok := FromJSON([]byte(tc.body)); ok {
				t.Fatalf("FromJSON(%s) 不应找到 usage", tc.body)
			}
		})
	}
}

func TestSSECollector(t *testing.T) {
	usageJSON := `{"id":"chunk-2","usage":{"prompt_tokens":10,"completion_tokens":20,"total_tokens":30,"prompt_tokens_details":{"cached_tokens":4},"completion_tokens_details":{"reasoning_tokens":6}}}`

	stream := "data: {\"id\":\"chunk-1\",\"choices\":[]}\n\n" +
		"data: " + usageJSON + "\n\n" +
		"data: [DONE]\n\n"

	t.Run("跨多次 Write 拆分也能解析", func(t *testing.T) {
		collector := NewSSECollector()
		// 故意用不规则的切片位置，模拟网络读取时一行 JSON 被拆成多块。
		chunks := []string{stream[:5], stream[5:37], stream[37:100], stream[100:]}
		for _, chunk := range chunks {
			n, err := collector.Write([]byte(chunk))
			if err != nil {
				t.Fatalf("Write() 返回错误: %v", err)
			}
			if n != len(chunk) {
				t.Fatalf("Write() 写入 %d 字节，期望 %d", n, len(chunk))
			}
		}

		got, ok := collector.Usage()
		if !ok {
			t.Fatal("Usage() 应找到 usage")
		}
		want := Usage{
			PromptTokens:     10,
			CompletionTokens: 20,
			TotalTokens:      30,
			CachedTokens:     4,
			ReasoningTokens:  6,
		}
		if got != want {
			t.Fatalf("Usage() = %+v，期望 %+v", got, want)
		}
	})

	t.Run("CRLF 换行", func(t *testing.T) {
		collector := NewSSECollector()
		_, _ = collector.Write([]byte("data: " + usageJSON + "\r\n\r\ndata: [DONE]\r\n\r\n"))

		if _, ok := collector.Usage(); !ok {
			t.Fatal("CRLF 格式的 SSE 应能解析出 usage")
		}
	})

	t.Run("最后一行没有换行时由 Usage 处理", func(t *testing.T) {
		collector := NewSSECollector()
		_, _ = collector.Write([]byte("data: " + usageJSON))

		if _, ok := collector.Usage(); !ok {
			t.Fatal("Usage() 应处理没有换行的最后一行")
		}
	})

	t.Run("没有 usage 时返回 false", func(t *testing.T) {
		collector := NewSSECollector()
		_, _ = collector.Write([]byte("data: {\"id\":\"chunk-1\",\"choices\":[]}\n\ndata: [DONE]\n\n"))

		if _, ok := collector.Usage(); ok {
			t.Fatal("没有 usage 时不应返回 true")
		}
	})

	t.Run("非 data 行被忽略", func(t *testing.T) {
		collector := NewSSECollector()
		_, _ = collector.Write([]byte(": keep-alive\nevent: message\ndata: [DONE]\n\n"))

		if _, ok := collector.Usage(); ok {
			t.Fatal("没有 usage 时不应返回 true")
		}
		if strings.Contains(string(collector.buffer), "data:") {
			t.Fatal("完整行处理后缓冲区应为空")
		}
	})
}
