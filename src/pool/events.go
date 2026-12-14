package pool

// events.go —— 事件存储:events.jsonl 逐行追加,序号按任务单调递增;
// Append 先写并 Sync(事件先于通知落盘),重开后序号连续。

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// 事件类型。
const (
	EventQueued         = "queued"
	EventStarted        = "started"
	EventRouteSelected  = "route_selected"
	EventQuotaExcluded  = "quota_excluded"
	EventRetry          = "retry"
	EventWaitingQuota   = "waiting_quota"
	EventBlocked        = "blocked"
	EventAwaitingReview = "awaiting_review"
	EventFailed         = "failed"
	EventInterrupted    = "interrupted"
	EventResumed        = "resumed"
)

// Event —— 一条状态事件。通知器与 watch 都以 (seq, type, detail) 为准。
type Event struct {
	Seq    uint64    `json:"seq"`
	Time   time.Time `json:"time"`
	TaskID string    `json:"task_id"`
	Type   string    `json:"type"`
	Detail string    `json:"detail,omitempty"`
}

// EventStore —— 一个任务的 events.jsonl。只在持锁 supervisor 内追加;
// watch 只读打开(用 Since / ReadAll,不创建文件)。
type EventStore struct {
	mu      sync.Mutex
	path    string
	f       *os.File
	lastSeq uint64
}

// OpenEventStore 打开(必要时创建)事件存储;重开时扫描已有事件恢复 lastSeq。
func OpenEventStore(dir string) (*EventStore, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("events: mkdir %s: %w", dir, err)
	}
	path := filepath.Join(dir, "events.jsonl")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("events: open %s: %w", path, err)
	}
	es := &EventStore{path: path, f: f}
	events, err := ReadEvents(path)
	if err != nil {
		f.Close()
		return nil, err
	}
	for _, ev := range events {
		if ev.Seq > es.lastSeq {
			es.lastSeq = ev.Seq
		}
	}
	return es, nil
}

// ReadEvents 只读解析 events.jsonl(文件不存在返回空,nil 错误 —— watch 新任务不报错)。
func ReadEvents(path string) ([]Event, error) {
	f, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("events: read %s: %w", path, err)
	}
	defer f.Close()
	var out []Event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var ev Event
		if err := json.Unmarshal(line, &ev); err != nil {
			// 半行(写入中断)跳过,不致命
			continue
		}
		out = append(out, ev)
	}
	return out, sc.Err()
}

// Append 追加事件:序号 = lastSeq+1,写入并 Sync 后才返回 ——
// 调用方随后才允许通知(事件先于通知落盘)。
func (es *EventStore) Append(taskID, typ, detail string) (Event, error) {
	es.mu.Lock()
	defer es.mu.Unlock()
	ev := Event{
		Seq:    es.lastSeq + 1,
		Time:   time.Now(),
		TaskID: taskID,
		Type:   typ,
		Detail: detail,
	}
	data, err := json.Marshal(ev)
	if err != nil {
		return Event{}, fmt.Errorf("events: marshal: %w", err)
	}
	data = append(data, '\n')
	if _, err := es.f.Write(data); err != nil {
		return Event{}, fmt.Errorf("events: append: %w", err)
	}
	if err := es.f.Sync(); err != nil {
		return Event{}, fmt.Errorf("events: sync: %w", err)
	}
	es.lastSeq = ev.Seq
	return ev, nil
}

// LastSeq 当前最大序号(无事件为 0)。
func (es *EventStore) LastSeq() uint64 {
	es.mu.Lock()
	defer es.mu.Unlock()
	return es.lastSeq
}

// Since 返回 seq > afterSeq 的事件(通知补发 / watch 跟随用)。
func (es *EventStore) Since(afterSeq uint64) ([]Event, error) {
	all, err := ReadEvents(es.path)
	if err != nil {
		return nil, err
	}
	var out []Event
	for _, ev := range all {
		if ev.Seq > afterSeq {
			out = append(out, ev)
		}
	}
	return out, nil
}

// Close 关闭文件。
func (es *EventStore) Close() error {
	es.mu.Lock()
	defer es.mu.Unlock()
	if es.f == nil {
		return nil
	}
	err := es.f.Close()
	es.f = nil
	return err
}
