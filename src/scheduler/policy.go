package scheduler

// policy.go —— 失败决策:重试 / 换路 / 等待 / 失败 / 阻塞。
//
// 尝试计数:每次 spawn 计一次,上限 MaxAttempts;等待额度刷新不 spawn,
// 不计尝试。transient 同路线退避 5s、20s(第三次失败即 failed)。

import (
	"time"

	"ccc/src/backend"
)

// MaxAttempts —— 实际执行尝试上限(每次 spawn 计一次)。
const MaxAttempts = 3

// TransientBackoff —— transient 失败的同路线退避序列(第 1、2 次失败后)。
var TransientBackoff = []time.Duration{5 * time.Second, 20 * time.Second}

// 决策动作。
const (
	ActionRetry        = "retry"         // 同路线退避后重试
	ActionSwitch       = "switch"        // 排除账户,立即换 Next 路线
	ActionWaitingQuota = "waiting_quota" // 无候选,等到 WaitUntil
	ActionBlocked      = "blocked"       // 无候选且无刷新时间
	ActionFailed       = "failed"        // other 或尝试用尽
)

// Decision —— 一次失败后的调度决定。
type Decision struct {
	Action    string
	Backoff   time.Duration // ActionRetry:退避时长
	WaitUntil time.Time     // ActionWaitingQuota:刷新点
	Next      backend.Route // ActionSwitch:下一条路线
	Detail    string        // 事件 detail(人读)
}

// DecideFailure —— 根据失败分类决定下一步。
//
//   - quota/auth:写运行时覆盖排除整个账户,立即选下一路线;无候选 →
//     waiting_quota(最早刷新点)或 blocked
//   - transient:attempt < MaxAttempts → 同路线退避重试;否则 failed
//   - other:直接 failed
//
// attempt = 已发生的 spawn 次数(含刚失败的这次)。本函数不增加计数 ——
// 计数是调用方 run 循环的职责,waiting_quota 决策不发生 spawn。
func (s *Scheduler) DecideFailure(kind backend.FailureKind, current backend.Route, attempt int, filter []string) Decision {
	switch kind {
	case backend.Quota, backend.Auth:
		entry := QuotaEntry{Reason: kind.String()}
		if kind == backend.Quota {
			zero := 0
			entry.Remaining = &zero
			// 路线配置里有人工维护的 reset_at → 覆盖继承,到点自动解封;
			// 没有则持续排除直到人工清覆盖文件(与 auth 一致)。
			for _, rc := range s.cfg.Routes {
				if rc.Name == current.Name && rc.Quota != nil {
					entry.ResetAt = rc.Quota.ResetAt
					break
				}
			}
		}
		// 覆盖写失败不阻断调度决策(下次启动仍在),只影响持久性;
		// 错误上抛给调用方记日志,决策照常。
		_ = s.overlay.Set(current.Account, entry)
		if next, ok := s.nextCandidate(current, filter); ok {
			return Decision{Action: ActionSwitch, Next: next,
				Detail: current.Account + " excluded (" + kind.String() + "), switch to " + next.Name}
		}
		if waitUntil, ok := s.WaitingPoint(filter); ok {
			return Decision{Action: ActionWaitingQuota, WaitUntil: waitUntil,
				Detail: "all candidates excluded, earliest reset at " + waitUntil.Format(time.RFC3339)}
		}
		return Decision{Action: ActionBlocked, Detail: "all candidates excluded, no reset time known"}

	case backend.Transient:
		if attempt < MaxAttempts {
			idx := attempt - 1
			if idx >= len(TransientBackoff) {
				idx = len(TransientBackoff) - 1
			}
			return Decision{Action: ActionRetry, Backoff: TransientBackoff[idx],
				Detail: "transient failure, retry same route after backoff"}
		}
		return Decision{Action: ActionFailed, Detail: "transient failure, attempts exhausted"}

	default: // Other
		return Decision{Action: ActionFailed, Detail: "unclassified failure"}
	}
}

// nextCandidate —— 排除 current 账户后的首条候选(排除已由 overlay 写入生效)。
func (s *Scheduler) nextCandidate(current backend.Route, filter []string) (backend.Route, bool) {
	for _, r := range s.Candidates(filter) {
		if r.Name != current.Name {
			return r, true
		}
	}
	return backend.Route{}, false
}
