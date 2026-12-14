package scheduler

// quota_test.go —— 运行时额度覆盖:写 quota-state.json,永不修改 scheduler.json。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"ccc/src/backend"
)

func fileHash(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// TestQuotaOverlayDoesNotMutateSchedulerJSON —— 运行时 quota/auth 错误写覆盖文件,
// scheduler.json 前后哈希一致。
func TestQuotaOverlayDoesNotMutateSchedulerJSON(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "scheduler.json")
	cfgJSON := `{"routes":[{"name":"cb-a","backend":"codebuddy","account":"acct-b","model":"glm","priority":10}],"notify":{"enabled":false,"argv":[]}}`
	if err := os.WriteFile(cfgPath, []byte(cfgJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	before := fileHash(t, cfgPath)

	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	overlayPath := filepath.Join(dir, "runs", "quota-state.json")
	overlay, err := LoadQuotaOverlay(overlayPath)
	if err != nil {
		t.Fatal(err)
	}
	s := New(cfg, overlay, NewFakeClock(testStart))

	// quota + auth 错误各写一次
	s.DecideFailure(backend.Quota, backend.Route{Name: "cb-a", Backend: "codebuddy", Account: "acct-b"}, 1, nil)

	if after := fileHash(t, cfgPath); after != before {
		t.Fatal("scheduler.json mutated by runtime quota handling")
	}
	// 覆盖文件已更新且可解析
	data, err := os.ReadFile(overlayPath)
	if err != nil {
		t.Fatalf("quota-state.json not written: %v", err)
	}
	var entries map[string]QuotaEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		t.Fatalf("quota-state.json invalid: %v", err)
	}
	if _, ok := entries["acct-b"]; !ok {
		t.Fatalf("account entry missing: %s", data)
	}
}

// TestQuotaOverlayAtomicWrite —— 覆盖写走临时文件 + rename;中断残留不破坏旧文件。
func TestQuotaOverlayAtomicWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "quota-state.json")
	o, err := LoadQuotaOverlay(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := o.Set("acct-b", QuotaEntry{Remaining: intPtr(0), Reason: "quota"}); err != nil {
		t.Fatal(err)
	}
	// 残留中断的临时文件
	if err := os.WriteFile(path+".tmp", []byte(`{"acct-b":{"rem`), 0o644); err != nil {
		t.Fatal(err)
	}
	o2, err := LoadQuotaOverlay(path)
	if err != nil {
		t.Fatal(err)
	}
	e, ok := o2.Get("acct-b", testStart)
	if !ok || e.Reason != "quota" {
		t.Fatalf("entry after stray tmp = %+v, %v", e, ok)
	}
}
