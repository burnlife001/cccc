package backend

// classify.go —— 失败分类:以 stream-json 最后一条 result 事件的 is_error 与
// 错误文本为准,结合退出码;不得仅凭退出码判断。
//
// 三个后端都输出 claude 风格 stream-json,分类逻辑共享。

import (
	"bufio"
	"bytes"
	"encoding/json"
	"strings"
)

// 分类标记(全部小写匹配)。顺序敏感:quota 先于 transient 判定 ——
// "429 insufficient_quota" 同时含 429 与额度标记,必须归 Quota(排除账户),
// 而 "429 rate_limit_error" 只含临时标记 → Transient(同路线退避)。
var quotaMarkers = []string{
	"insufficient_quota", "insufficient quota", "quota exceeded", "quota_exceeded",
	"exceeded your current quota", "out of extra usage", "payment required",
	"402", "insufficient balance", "余额不足", "额度",
}

var authMarkers = []string{
	"401", "403", "unauthorized", "forbidden", "authentication_error",
	"invalid api key", "invalid x-api-key", "not logged in", "run /login",
}

var transientMarkers = []string{
	"429", "rate_limit", "rate limit", "too many requests", "overloaded",
	"temporarily unavailable", "timeout", "timed out", "502", "503", "529",
}

func containsAny(text string, markers []string) bool {
	for _, m := range markers {
		if strings.Contains(text, m) {
			return true
		}
	}
	return false
}

// ClassifyOutcome —— 分类规则:
//   - 退出码 0 且 !is_error → Success
//   - 其余情况按 result 错误文本 + stderr 尾部匹配 quota → auth → transient;
//     都不中 → Other(普通非零退出不得凭退出码猜类别)
func ClassifyOutcome(o Outcome) FailureKind {
	if o.ExitCode == 0 && !o.IsError {
		return Success
	}
	text := strings.ToLower(o.ResultText + "\n" + o.StderrTail)
	switch {
	case containsAny(text, quotaMarkers):
		return Quota
	case containsAny(text, authMarkers):
		return Auth
	case containsAny(text, transientMarkers):
		return Transient
	}
	return Other
}

// OutcomeFromStream —— 从 stream-json 输出提取最后一条 result 事件的
// is_error 与 result 文本,与退出码、stderr 尾部合成 Outcome。
// 无 result 事件(进程崩溃/输出不可解析)时 IsError=false,分类落到退出码 + 文本。
func OutcomeFromStream(exitCode int, streamJSON, stderrTail []byte) Outcome {
	o := Outcome{ExitCode: exitCode, StderrTail: string(stderrTail)}
	sc := bufio.NewScanner(bytes.NewReader(streamJSON))
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev struct {
			Type    string `json:"type"`
			IsError bool   `json:"is_error"`
			Result  string `json:"result"`
		}
		if err := json.Unmarshal(line, &ev); err != nil {
			continue
		}
		if ev.Type == "result" {
			o.IsError = ev.IsError
			o.ResultText = ev.Result
		}
	}
	return o
}

// 各后端的 Classify 全部委托共享实现(分类口径一致,差异在 Build)。
func (Claude) Classify(o Outcome) FailureKind    { return ClassifyOutcome(o) }
func (CodeBuddy) Classify(o Outcome) FailureKind { return ClassifyOutcome(o) }
func (Cursor) Classify(o Outcome) FailureKind    { return ClassifyOutcome(o) }
