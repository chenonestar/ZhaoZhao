package search

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/chenonestar/zhaozhao/internal/norm"
	"github.com/chenonestar/zhaozhao/internal/synonym"
)

func synEngine(t *testing.T) *Engine {
	t.Helper()
	now := time.Now()
	e := newEngine(t, []doc{
		{rel: "a/原词.txt", text: "这台电脑需要维修", mtime: now.Add(-time.Hour)},
		{rel: "a/同义词.txt", text: "这台计算机需要维修", mtime: now},
		{rel: "a/无关.txt", text: "今天天气很好", mtime: now},
		{rel: "a/组合.txt", text: "微机维修记录", mtime: now},
	})
	o := norm.Options{Simplify: true}
	d := synonym.Build(o.String, nil, nil)
	e.Syn = func() *synonym.Dict { return d }
	return e
}

func TestSynonymExpansion(t *testing.T) {
	e := synEngine(t)
	for _, sort := range []string{"", "mtime"} { // 快速路径和逐个排序的路径
		r, err := e.Search(context.Background(), Params{Query: "电脑", Sort: sort})
		if err != nil {
			t.Fatal(err)
		}
		if r.Total != 3 || len(r.Synonyms) != 1 || r.Synonyms[0].Word != "电脑" || !slices.Contains(r.Synonyms[0].Alts, "计算机") {
			t.Fatalf("sort=%q: %+v", sort, r)
		}
		if sort == "" && (r.Results[0].Name != "原词.txt" || r.Results[0].Syn || !r.Results[1].Syn) {
			t.Fatalf("原词的结果应排在前面：%+v", r.Results)
		}
		for _, x := range r.Results {
			if x.Name == "同义词.txt" && (len(x.Snippets) == 0 || len(x.Snippets[0].Marks) == 0) {
				t.Fatalf("同义词应高亮：%+v", x)
			}
		}
	}
	// 连着写的词：电脑维修 → 计算机维修、微机维修……
	if got := names(t, e, "电脑维修"); !slices.Equal(got, []string{"组合.txt"}) {
		t.Fatalf("电脑维修 → %v", got)
	}
	// 引号短语、排除条件不扩展；关掉同义词时不扩展
	if got := names(t, e, `"电脑"`); !slices.Equal(got, []string{"原词.txt"}) {
		t.Fatalf(`"电脑" → %v`, got)
	}
	if got := names(t, e, "维修 -电脑"); !slices.Equal(got, []string{"同义词.txt", "组合.txt"}) {
		t.Fatalf("维修 -电脑 → %v", got)
	}
	r, _ := e.Search(context.Background(), Params{Query: "电脑", NoSynonyms: true})
	if r.Total != 1 || len(r.Synonyms) != 0 {
		t.Fatalf("关掉同义词：%+v", r)
	}
	// 预览里同义词也高亮
	r, _ = e.Search(context.Background(), Params{Query: "电脑"})
	for _, x := range r.Results {
		if x.Name != "同义词.txt" {
			continue
		}
		pv, err := e.Preview(x.ID, Params{Query: "电脑"})
		if err != nil || len(pv.Hits) != 1 {
			t.Fatalf("预览：%+v %v", pv, err)
		}
		return
	}
	t.Fatal("没有找到同义词.txt")
}
