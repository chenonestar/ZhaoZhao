package search

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestPyMatch(t *testing.T) {
	cases := []struct {
		name, q    string
		ok, full   bool
		start, end int
	}{
		{"张三的合同.docx", "zhangsan", true, true, 0, 2},
		{"张三的合同.docx", "zs", true, false, 0, 2},
		{"张三的合同.docx", "zhangs", true, false, 0, 2},
		{"张三的合同.docx", "zhsan", true, false, 0, 2},
		{"张三的合同.docx", "hetong", true, true, 3, 5},
		{"张三的合同.docx", "heto", true, true, 3, 5}, // 最后一个字只输入一部分
		{"重庆出差.xlsx", "chongqing", true, true, 0, 2},
		{"重庆出差.xlsx", "zhongqing", true, true, 0, 2}, // 多音字每种读音都算
		{"绿化方案.doc", "lvhua", true, true, 0, 2},
		{"绿化方案.doc", "luhua", true, true, 0, 2},
		{"2025年 工作 总结.doc", "gongzuozongjie", true, true, 6, 11}, // 中间的空格跳过
		{"report.docx", "report", false, false, 0, 0},            // 纯英文不算（正常搜索就能找到）
		{"张三的合同.docx", "lisi", false, false, 0, 0},
		{"Q季度报告", "qjdbg", true, false, 0, 5},
	}
	for _, c := range cases {
		s, e, full, ok := pyMatchName(c.name, c.q)
		if ok != c.ok || (ok && (full != c.full || s != c.start || e != c.end)) {
			t.Errorf("%s / %s: ok=%v full=%v [%d,%d)，想要 ok=%v full=%v [%d,%d)", c.name, c.q, ok, full, s, e, c.ok, c.full, c.start, c.end)
		}
	}
}

func TestPinyinSearch(t *testing.T) {
	now := time.Now()
	e := newEngine(t, []doc{
		{rel: "a/张三的合同.docx", text: "正文", mtime: now},
		{rel: "a/装饰报价.xlsx", text: "正文", mtime: now},
		{rel: "a/zs-notes.txt", text: "english", mtime: now},
		{rel: "a/李四.txt", text: "里面提到 zhangsan", mtime: now},
	})
	on := true
	e.Pinyin = func() bool { return on }
	r, err := e.Search(context.Background(), Params{Query: "zhangsan"})
	if err != nil {
		t.Fatal(err)
	}
	// 内容里有字母原文的排在前面，拼音命中文件名的接在后面
	if r.Total != 2 || r.Results[0].Name != "李四.txt" || r.Results[1].Name != "张三的合同.docx" || !r.Results[1].Pinyin ||
		fmt.Sprint(r.Results[1].NameMarks) != "[[0 2]]" {
		t.Fatalf("%+v", r.Results)
	}
	// 首字母：张三、装饰都对上；zs-notes 正常搜索命中（不算拼音）
	r, _ = e.Search(context.Background(), Params{Query: "zs"})
	if r.Total != 3 || r.Results[0].Name != "zs-notes.txt" || r.Results[0].Pinyin {
		t.Fatalf("%+v", r.Results)
	}
	// 仅内容、带汉字的查询、关掉设置时不按拼音
	for _, p := range []Params{{Query: "zhangsan", Scope: "content"}, {Query: "zhangsan 合同"}} {
		r, _ = e.Search(context.Background(), p)
		for _, x := range r.Results {
			if x.Pinyin {
				t.Fatalf("%+v: %+v", p, r.Results)
			}
		}
	}
	on = false
	if r, _ = e.Search(context.Background(), Params{Query: "zs"}); r.Total != 1 {
		t.Fatalf("关掉后：%+v", r.Results)
	}
	on = true
	pv, err := e.Preview(r.Results[0].ID, Params{Query: "zs"})
	if err != nil || len(pv.NameMarks) != 1 {
		t.Fatalf("预览：%+v %v", pv, err)
	}
}

func BenchmarkPinyinSearch(b *testing.B) {
	var names []pyName
	base := []rune("关于二〇二五年第三季度工作总结报告的通知（定稿）张三李四王五重庆长沙")
	for i := 0; i < 150000; i++ {
		k := i % len(base)
		rs := append(append([]rune{}, base[k:]...), base[:k]...)
		names = append(names, pyName{id: int64(i), rs: rs[:20]})
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		pinyinSearch(names, "zhangsanlisi")
		pinyinSearch(names, "zs")
	}
}
