// jsonorder_test.go —— 保序 JSON 类型的纯函数单测。
package base

import (
	"strings"
	"testing"
)

func mustParse(t *testing.T, s string) Jval {
	t.Helper()
	v, err := ParseOrderedJSON([]byte(s))
	if err != nil {
		t.Fatalf("ParseOrderedJSON(%q): %v", s, err)
	}
	return v
}

func TestParseOrderedJSONPreservesKeyOrder(t *testing.T) {
	v := mustParse(t, `{"b":1,"a":2,"c":3}`)
	if v.Kind != JObject {
		t.Fatalf("kind = %v; want object", v.Kind)
	}
	want := []string{"b", "a", "c"}
	if len(v.Keys) != len(want) {
		t.Fatalf("keys = %v; want %v", v.Keys, want)
	}
	for i, k := range want {
		if v.Keys[i] != k {
			t.Fatalf("key order broken at %d: got %v want %v", i, v.Keys, want)
		}
	}
}

func TestParseOrderedJSONRejectsTrailingGarbage(t *testing.T) {
	if _, err := ParseOrderedJSON([]byte(`{"a":1} {"b":2}`)); err == nil {
		t.Fatal("trailing second value must be rejected")
	}
}

func TestMarshalOrderedCompactScalarArray(t *testing.T) {
	v := mustParse(t, `{"allow":["Bash","Edit","Read"]}`)
	got := v.MarshalOrdered(0)
	want := "{\n  \"allow\": [\"Bash\",\"Edit\",\"Read\"]\n}"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestMarshalOrderedExpandsObjectArray(t *testing.T) {
	v := mustParse(t, `{"hooks":[{"type":"command","command":"x"}]}`)
	got := v.MarshalOrdered(0)
	if !strings.Contains(got, "[\n") {
		t.Errorf("object array must be expanded one per line:\n%s", got)
	}
	if strings.Contains(got, `["`) {
		t.Errorf("object array must not be compact:\n%s", got)
	}
}

func TestMarshalOrderedNumbersKeepLiteral(t *testing.T) {
	v := mustParse(t, `{"timeout":5,"big":60000}`)
	got := v.MarshalOrdered(0)
	if !strings.Contains(got, `"timeout": 5`) || !strings.Contains(got, `"big": 60000`) {
		t.Errorf("number literals must be preserved:\n%s", got)
	}
}

func TestMarshalOrderedDocTrailingNewline(t *testing.T) {
	b := MarshalOrderedDoc(mustParse(t, `{"a":1}`))
	if !strings.HasSuffix(string(b), "}\n") {
		t.Errorf("MarshalOrderedDoc must end with single \\n: %q", string(b))
	}
}

func TestJvalSetPreservesPositionAndDelete(t *testing.T) {
	v := mustParse(t, `{"a":1,"b":2,"c":3}`)
	b, _ := v.Get("b")
	b.Set("x", Jstr("y")) // b 是拷贝?——Get 返回拷贝,这里直接改顶层
	_ = b
	nv := Jstr("9")
	v.Set("b", nv) // 原位替换
	if v.Keys[1] != "b" {
		t.Fatalf("set must preserve position: keys=%v", v.Keys)
	}
	if v.Vals["b"].Str != "9" {
		t.Fatalf("set value lost: %+v", v.Vals["b"])
	}
	v.Delete("a")
	if len(v.Keys) != 2 || v.Keys[0] != "b" {
		t.Fatalf("delete broken: keys=%v", v.Keys)
	}
}

func TestMergeOrderedSecondaryOnlyKeysAppendedInOrder(t *testing.T) {
	primary := mustParse(t, `{"a":1}`)
	secondary := mustParse(t, `{"x":1,"y":2}`)
	got := MergeOrdered(primary, secondary)
	want := []string{"a", "x", "y"}
	for i, k := range want {
		if got.Keys[i] != k {
			t.Fatalf("key order = %v; want %v", got.Keys, want)
		}
	}
}
