package synonym

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func lower(s string) string { return strings.ToLower(s) }

func TestBuiltinAndFilters(t *testing.T) {
	start := time.Now()
	d := Build(lower, nil, nil)
	t.Logf("%d 个词，最长 %d 字，用时 %v", d.Len(), d.MaxLen(), time.Since(start))
	if !slices.Contains(d.Lookup("电脑"), "计算机") || !slices.Contains(d.Lookup("计算机"), "电脑") {
		t.Fatalf("电脑 → %v", d.Lookup("电脑"))
	}
	if !slices.Contains(d.Lookup("工资"), "薪资") {
		t.Fatalf("工资 → %v", d.Lookup("工资"))
	}
	// 不扩展成单字，不用大组（公司 → 店、铺、号……），一个词最多 MaxAlts 个
	for w, alts := range d.alts {
		if len(alts) > MaxAlts {
			t.Fatalf("%s 有 %d 个同义词", w, len(alts))
		}
		for _, a := range alts {
			if len([]rune(a)) < 2 {
				t.Fatalf("%s → 单字 %s", w, a)
			}
		}
	}
	if d.Lookup("公司") != nil {
		t.Fatalf("公司 → %v", d.Lookup("公司"))
	}
	if d.MaxLen() > 4 {
		t.Fatalf("最长 %d", d.MaxLen())
	}
}

func TestCustomAndBlock(t *testing.T) {
	d := Build(lower, []string{"PPT，幻灯片、演示文稿", "  "}, []string{"电脑 计算机"})
	if got := d.Lookup("ppt"); !slices.Equal(got, []string{"幻灯片", "演示文稿"}) {
		t.Fatalf("ppt → %v", got)
	}
	if got := d.Lookup("幻灯片"); len(got) == 0 || got[0] != "PPT" {
		t.Fatalf("幻灯片 → %v（补充的排在前面）", got)
	}
	if slices.Contains(d.Lookup("电脑"), "计算机") || slices.Contains(d.Lookup("计算机"), "电脑") {
		t.Fatal("去掉的词对两个方向都不应再带上")
	}
	if !slices.Contains(d.Lookup("电脑"), "微机") {
		t.Fatalf("同组其他词还在：%v", d.Lookup("电脑"))
	}
}
