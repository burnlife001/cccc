package pool

// events_test.go —— 事件存储:序号单调、落盘耐久(先落盘再通知的前提)、
// 重开后序号连续。

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// TestEventStoreMonotonicAndDurable —— 重开存储后序号连续;Append 返回时
// 事件已落盘(新打开一个 reader 立刻能读到,通知器据此保证事件先于通知)。
func TestEventStoreMonotonicAndDurable(t *testing.T) {
	dir := t.TempDir()
	es, err := OpenEventStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, typ := range []string{EventQueued, EventStarted, EventRouteSelected} {
		if _, err := es.Append("task-1", typ, ""); err != nil {
			t.Fatalf("Append %s: %v", typ, err)
		}
	}
	if es.LastSeq() != 3 {
		t.Fatalf("LastSeq = %d, want 3", es.LastSeq())
	}

	// 耐久:不经过 EventStore,直接读文件,三条都在(Append 已 Sync)
	f, err := os.Open(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var seqs []uint64
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var ev Event
		if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
			t.Fatalf("event line not valid JSON: %v", err)
		}
		seqs = append(seqs, ev.Seq)
	}
	f.Close()
	if len(seqs) != 3 || seqs[0] != 1 || seqs[1] != 2 || seqs[2] != 3 {
		t.Fatalf("durable seqs = %v, want [1 2 3]", seqs)
	}

	// 重开:序号连续
	es.Close()
	es2, err := OpenEventStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer es2.Close()
	if es2.LastSeq() != 3 {
		t.Fatalf("reopened LastSeq = %d, want 3", es2.LastSeq())
	}
	ev, err := es2.Append("task-1", EventAwaitingReview, "")
	if err != nil {
		t.Fatal(err)
	}
	if ev.Seq != 4 {
		t.Fatalf("seq after reopen = %d, want 4", ev.Seq)
	}
}

func TestEventStoreSince(t *testing.T) {
	dir := t.TempDir()
	es, err := OpenEventStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer es.Close()
	for i := 0; i < 5; i++ {
		if _, err := es.Append("task-1", EventRetry, ""); err != nil {
			t.Fatal(err)
		}
	}
	events, err := es.Since(2)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 3 || events[0].Seq != 3 || events[2].Seq != 5 {
		t.Fatalf("Since(2) = %+v, want seq 3..5", events)
	}
}
