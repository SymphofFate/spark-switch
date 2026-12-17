package auth

import "testing"

func TestValidate(t *testing.T) {
	const key = "AbCdEf1234567890"

	authenticator := New(key)

	cases := []struct {
		name     string
		provided string
		want     bool
	}{
		{name: "正确的 Key", provided: key, want: true},
		{name: "错误的 Key", provided: "wrong-key", want: false},
		{name: "空 Key", provided: "", want: false},
		{name: "只匹配前缀", provided: key[:8], want: false},
		{name: "大小写不同", provided: "abcdef1234567890", want: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := authenticator.Validate(tc.provided); got != tc.want {
				t.Fatalf("Validate(%q) = %v，期望 %v", tc.provided, got, tc.want)
			}
		})
	}
}

func TestValidateMultipleKeys(t *testing.T) {
	authenticator := New("key-one", "key-two")

	for _, key := range []string{"key-one", "key-two"} {
		if !authenticator.Validate(key) {
			t.Fatalf("Validate(%q) = false，期望 true", key)
		}
	}
	if authenticator.Validate("key-three") {
		t.Fatal("未配置的 Key 不应通过校验")
	}
}

func TestEmptyKeysFailClosed(t *testing.T) {
	// 包含 nil receiver，验证未正确注入 Authenticator 时也不会放行请求。
	authenticators := []*Authenticator{
		nil,
		New(),
		New("", "   "),
	}

	for _, authenticator := range authenticators {
		if authenticator.HasKeys() {
			t.Fatal("没有配置有效 Key 时 HasKeys() 应为 false")
		}
		if authenticator.Validate("anything") {
			t.Fatal("没有配置有效 Key 时 Validate() 应始终返回 false")
		}
	}
}

func TestNewTrimsKeys(t *testing.T) {
	authenticator := New("  key-one  ")
	if !authenticator.Validate("key-one") {
		t.Fatal("New 应去掉 Key 前后的空白")
	}
	if !authenticator.HasKeys() {
		t.Fatal("配置了有效 Key 时 HasKeys() 应为 true")
	}
}
