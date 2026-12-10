package backend

// classify_test.go —— 失败分类契约:以 result.is_error + 错误文本为准,
// 不得仅凭退出码。fixture 覆盖额度 429、临时 429、401/403、402、普通非零退出。

import (
	"testing"
)

// TestClassifyUsesResultIsError —— is_error 优先于退出码:
// 退出码 0 但 result.is_error=true 时不得判 Success。
func TestClassifyUsesResultIsError(t *testing.T) {
	got := ClassifyOutcome(Outcome{
		ExitCode:   0,
		IsError:    true,
		ResultText: "API Error: 429 insufficient_quota",
	})
	if got != Quota {
		t.Fatalf("exit 0 + is_error(quota) = %v, want Quota", got)
	}

	got = ClassifyOutcome(Outcome{ExitCode: 1, IsError: false})
	if got != Other {
		t.Fatalf("bare non-zero exit = %v, want Other", got)
	}

	got = ClassifyOutcome(Outcome{ExitCode: 0, IsError: false, ResultText: "done"})
	if got != Success {
		t.Fatalf("clean exit = %v, want Success", got)
	}
}

// TestClassifyFixtures —— 表驱动 fixture:真实形态的 result 错误文本。
func TestClassifyFixtures(t *testing.T) {
	cases := []struct {
		name string
		o    Outcome
		want FailureKind
	}{
		{
			name: "quota_429_insufficient_quota",
			o: Outcome{ExitCode: 1, IsError: true,
				ResultText: `API Error: 429 {"type":"error","error":{"type":"insufficient_quota","message":"You exceeded your current quota"}}`},
			want: Quota,
		},
		{
			name: "quota_429_out_of_extra_usage",
			o: Outcome{ExitCode: 1, IsError: true,
				ResultText: "You're out of extra usage. Your quota will reset at 2026-11-30T00:00:00Z"},
			want: Quota,
		},
		{
			name: "transient_429_rate_limit",
			o: Outcome{ExitCode: 1, IsError: true,
				ResultText: `API Error: 429 {"type":"error","error":{"type":"rate_limit_error","message":"Too many requests"}}`},
			want: Transient,
		},
		{
			name: "auth_401",
			o: Outcome{ExitCode: 1, IsError: true,
				ResultText: `API Error: 401 {"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`},
			want: Auth,
		},
		{
			name: "auth_403_forbidden",
			o: Outcome{ExitCode: 1, IsError: true,
				StderrTail: "403 Forbidden: access denied for this account"},
			want: Auth,
		},
		{
			name: "auth_not_logged_in",
			o: Outcome{ExitCode: 1, IsError: true,
				ResultText: "Not logged in · Please run /login"},
			want: Auth,
		},
		{
			name: "quota_402_payment_required",
			o: Outcome{ExitCode: 1, IsError: true,
				ResultText: "402 Payment Required: insufficient balance"},
			want: Quota,
		},
		{
			name: "plain_nonzero_exit",
			o:    Outcome{ExitCode: 2, IsError: false, StderrTail: "some random crash"},
			want: Other,
		},
		{
			name: "transient_overloaded",
			o: Outcome{ExitCode: 1, IsError: true,
				ResultText: `API Error: 529 {"type":"error","error":{"type":"overloaded_error"}}`},
			want: Transient,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyOutcome(tc.o); got != tc.want {
				t.Fatalf("ClassifyOutcome = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestOutcomeFromStream —— 从 stream-json 提取最后一条 result 事件的 is_error/result,
// 与退出码、stderr 尾部合成 Outcome。
func TestOutcomeFromStream(t *testing.T) {
	stream := []byte(`{"type":"assistant","message":{"content":[{"type":"text","text":"working"}]}}
{"type":"result","subtype":"error_during_execution","is_error":true,"result":"API Error: 401 unauthorized"}
`)
	o := OutcomeFromStream(1, stream, []byte("tail"))
	if !o.IsError {
		t.Fatal("IsError not extracted from result event")
	}
	if o.ResultText != "API Error: 401 unauthorized" {
		t.Fatalf("ResultText = %q", o.ResultText)
	}
	if o.ExitCode != 1 || o.StderrTail != "tail" {
		t.Fatalf("Outcome = %+v", o)
	}
	if got := ClassifyOutcome(o); got != Auth {
		t.Fatalf("classify = %v, want Auth", got)
	}

	// 无 result 事件:保留退出码,IsError=false
	o = OutcomeFromStream(3, []byte("not json\n"), nil)
	if o.IsError || o.ExitCode != 3 {
		t.Fatalf("no-result outcome = %+v", o)
	}
}
