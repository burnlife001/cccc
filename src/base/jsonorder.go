// jsonorder.go —— 保序 JSON 值类型:解码保 key 顺序,marshal 复刻模板排版。
//
// 背景:settings.json 由模板(settings.template.json)+ 占位符替换合成。
// 用 map[string]any 会丢顺序(json.Marshal 按字母序),所以自建轻量值类型:
//   - 对象保插入序(模板文件顺序)
//   - 数字保字面文本(json.Number),"5" 不会变成 "5.0"
//   - marshal 规则:2 空格缩进;纯标量数组单行紧凑(["Bash","Edit",...]);
//     含对象的数组逐元素展开(hooks);末尾 \n 由
//     MarshalOrderedDoc 追加
//
// 纯函数,无 IO,跨平台(测试不依赖 Windows)。
package base

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

type jkind uint8

const (
	JObject jkind = iota
	JArray
	JString
	jNumber
	jBool
	jNull
)

// Jval —— 有序 JSON 值。对象用 Keys+Vals 保序;数组保序;标量存原值。
type Jval struct {
	Kind jkind
	Keys []string        // 对象 key 顺序
	Vals map[string]Jval // 对象成员
	Arr  []Jval          // 数组元素
	Str  string          // JString
	num  json.Number     // jNumber(字面文本)
	bl   bool            // jBool
}

func Jstr(s string) Jval   { return Jval{Kind: JString, Str: s} }
func jnum(lit string) Jval { return Jval{Kind: jNumber, num: json.Number(lit)} }
func jbool(b bool) Jval    { return Jval{Kind: jBool, bl: b} }
func jnull() Jval          { return Jval{Kind: jNull} }

func newJObject() Jval {
	return Jval{Kind: JObject, Vals: map[string]Jval{}}
}

// Get —— 对象按键取值。
func (v Jval) Get(key string) (Jval, bool) {
	if v.Kind != JObject {
		return Jval{}, false
	}
	val, ok := v.Vals[key]
	return val, ok
}

// Set —— 对象设值:已存在的 key 原位替换(保位置),新 key 追加到末尾。
func (v *Jval) Set(key string, val Jval) {
	if v.Kind != JObject {
		return
	}
	if v.Vals == nil {
		v.Vals = map[string]Jval{}
	}
	if _, ok := v.Vals[key]; !ok {
		v.Keys = append(v.Keys, key)
	}
	v.Vals[key] = val
}

// Delete —— 对象删键。返回是否删到了。
func (v *Jval) Delete(key string) bool {
	if v.Kind != JObject {
		return false
	}
	if _, ok := v.Vals[key]; !ok {
		return false
	}
	delete(v.Vals, key)
	for i, k := range v.Keys {
		if k == key {
			v.Keys = append(v.Keys[:i], v.Keys[i+1:]...)
			break
		}
	}
	return true
}

// Clone —— 深拷贝。merge / 渲染共用,保证输入不被改。
func (v Jval) Clone() Jval {
	out := v
	switch v.Kind {
	case JObject:
		out.Vals = make(map[string]Jval, len(v.Vals))
		for k, val := range v.Vals {
			out.Vals[k] = val.Clone()
		}
		out.Keys = append([]string(nil), v.Keys...)
	case JArray:
		out.Arr = make([]Jval, len(v.Arr))
		for i, item := range v.Arr {
			out.Arr[i] = item.Clone()
		}
	}
	return out
}

// MergeOrdered —— 深合并,primary 赢:
//   - 两边都是对象 → 递归合并:primary 的 key 顺序主导,secondary-only 的
//     key 按 secondary 顺序追加;嵌套对象递归(primary 内部赢);
//     标量/数组 primary 赢(数组整体替换,不拼接)
//   - 其它情况 primary 原样赢
//
// 不改输入(两边都 clone)。对应旧 mergeSettingsObjects 的语义,只是保序。
func MergeOrdered(primary, secondary Jval) Jval {
	if primary.Kind != JObject || secondary.Kind != JObject {
		return primary.Clone()
	}
	out := primary.Clone()
	for _, k := range secondary.Keys {
		sv := secondary.Vals[k]
		pv, ok := out.Vals[k]
		if !ok {
			out.Set(k, sv.Clone())
			continue
		}
		if pv.Kind == JObject && sv.Kind == JObject {
			out.Vals[k] = MergeOrdered(pv, sv)
			continue
		}
		// primary 的标量/数组赢;对象 vs 非对象也是 primary 赢
	}
	return out
}

// ---------- 解码(encoding/json token 流,保序) ----------

// ParseOrderedJSON —— 解码 JSON 文本为保序 Jval。顶层必须是单个完整值,
// 尾部垃圾 / 多值 → 报错。
func ParseOrderedJSON(data []byte) (Jval, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	v, err := parseJValue(dec)
	if err != nil {
		return Jval{}, err
	}
	if dec.More() {
		return Jval{}, fmt.Errorf("jsonorder: trailing data after top-level value")
	}
	return v, nil
}

func parseJValue(dec *json.Decoder) (Jval, error) {
	tok, err := dec.Token()
	if err != nil {
		return Jval{}, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			o := newJObject()
			for dec.More() {
				ktok, err := dec.Token()
				if err != nil {
					return Jval{}, err
				}
				key, ok := ktok.(string)
				if !ok {
					return Jval{}, fmt.Errorf("jsonorder: object key not a string: %v", ktok)
				}
				val, err := parseJValue(dec)
				if err != nil {
					return Jval{}, err
				}
				o.Set(key, val)
			}
			if _, err := dec.Token(); err != nil { // consume '}'
				return Jval{}, err
			}
			return o, nil
		case '[':
			a := Jval{Kind: JArray}
			for dec.More() {
				item, err := parseJValue(dec)
				if err != nil {
					return Jval{}, err
				}
				a.Arr = append(a.Arr, item)
			}
			if _, err := dec.Token(); err != nil { // consume ']'
				return Jval{}, err
			}
			return a, nil
		default:
			return Jval{}, fmt.Errorf("jsonorder: unexpected delimiter %q", t)
		}
	case string:
		return Jstr(t), nil
	case json.Number:
		return jnum(t.String()), nil
	case bool:
		return jbool(t), nil
	case nil:
		return jnull(), nil
	default:
		return Jval{}, fmt.Errorf("jsonorder: unexpected token %T", tok)
	}
}

// ---------- marshal ----------

// MarshalOrdered —— 2 空格缩进序列化,不带末尾换行。
func (v Jval) MarshalOrdered(indent int) string {
	var b strings.Builder
	v.writeTo(&b, indent)
	return b.String()
}

// MarshalOrderedDoc —— MarshalOrdered + 单个末尾 "\n"(settings.json 惯例)。
func MarshalOrderedDoc(v Jval) []byte {
	return []byte(v.MarshalOrdered(0) + "\n")
}

func (v Jval) writeTo(b *strings.Builder, indent int) {
	pad := strings.Repeat(" ", indent)
	next := indent + 2
	switch v.Kind {
	case JObject:
		if len(v.Keys) == 0 {
			b.WriteString("{}")
			return
		}
		b.WriteString("{\n")
		for i, k := range v.Keys {
			if i > 0 {
				b.WriteString(",\n")
			}
			b.WriteString(strings.Repeat(" ", next))
			b.WriteString(strconv.Quote(k))
			b.WriteString(": ")
			v.Vals[k].writeTo(b, next)
		}
		b.WriteString("\n" + pad + "}")
	case JArray:
		if len(v.Arr) == 0 {
			b.WriteString("[]")
			return
		}
		if allScalar(v.Arr) {
			// 纯标量数组单行紧凑:["Bash","Edit",...](permissions.allow)
			b.WriteString("[")
			for i, item := range v.Arr {
				if i > 0 {
					b.WriteString(",")
				}
				item.writeTo(b, indent)
			}
			b.WriteString("]")
			return
		}
		// 含对象/数组 → 逐元素展开(hooks)
		b.WriteString("[\n")
		for i, item := range v.Arr {
			if i > 0 {
				b.WriteString(",\n")
			}
			b.WriteString(strings.Repeat(" ", next))
			item.writeTo(b, next)
		}
		b.WriteString("\n" + pad + "]")
	case JString:
		s, _ := json.Marshal(v.Str)
		b.Write(s)
	case jNumber:
		b.WriteString(v.num.String())
	case jBool:
		if v.bl {
			b.WriteString("true")
		} else {
			b.WriteString("false")
		}
	case jNull:
		b.WriteString("null")
	}
}

func allScalar(items []Jval) bool {
	for _, it := range items {
		switch it.Kind {
		case JObject, JArray:
			return false
		}
	}
	return true
}
