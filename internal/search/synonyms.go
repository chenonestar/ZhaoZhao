package search

import (
	"github.com/chenonestar/zhaozhao/internal/norm"
	"github.com/chenonestar/zhaozhao/internal/query"
	"github.com/chenonestar/zhaozhao/internal/synonym"
)

// SynUse 是这次搜索自动带上的一个词的同义词（显示在搜索框下，可以逐个去掉）。
type SynUse struct {
	Word string   `json:"word"`
	Alts []string `json:"alts"`
}

// maxSynVariants 是一个词最多扩展成几种写法（不含原词）。
const maxSynVariants = 30

// expandSynonyms 把查询里的普通词换成「原词 或 同义词」。不扩展的：加引号的短语、带 ~ 的模糊词、
// 排除条件（-词）、NEAR、正则。连着写的词（如「电脑维修」）按词表从左往右找最长的词，逐个换成同义词。
func expandSynonyms(n query.Node, d *synonym.Dict, o norm.Options, uses *[]SynUse) query.Node {
	switch t := n.(type) {
	case *query.And:
		items := make([]query.Node, len(t.Items))
		for i, c := range t.Items {
			items[i] = expandSynonyms(c, d, o, uses)
		}
		return &query.And{Items: items}
	case *query.Or:
		items := make([]query.Node, len(t.Items))
		for i, c := range t.Items {
			items[i] = expandSynonyms(c, d, o, uses)
		}
		return &query.Or{Items: items}
	case *query.Term:
		if t.Phrase || t.Fuzzy {
			return t
		}
		vs := synVariants(t.Text, d, o, uses)
		if len(vs) == 0 {
			return t
		}
		items := []query.Node{t}
		for _, v := range vs {
			items = append(items, &query.Term{Text: v, NameOnly: t.NameOnly})
		}
		return &query.Or{Items: items}
	}
	return n
}

func synVariants(text string, d *synonym.Dict, o norm.Options, uses *[]SynUse) []string {
	raw := []rune(text)
	nr := o.Runes(text) // 归一化一个字符对一个字符，下标与 raw 一致
	if len(nr) != len(raw) {
		return nil
	}
	if alts := d.Lookup(string(nr)); len(alts) > 0 {
		addUse(uses, text, alts)
		return alts
	}
	var out []string
	for i := 0; i < len(nr) && len(out) < maxSynVariants; {
		l := min(d.MaxLen(), len(nr)-i)
		for ; l >= 2; l-- {
			if alts := d.Lookup(string(nr[i : i+l])); len(alts) > 0 {
				addUse(uses, string(raw[i:i+l]), alts)
				for _, a := range alts {
					if len(out) >= maxSynVariants {
						break
					}
					out = append(out, string(raw[:i])+a+string(raw[i+l:]))
				}
				break
			}
		}
		if l >= 2 {
			i += l
		} else {
			i++
		}
	}
	return out
}

func addUse(uses *[]SynUse, w string, alts []string) {
	for _, u := range *uses {
		if u.Word == w {
			return
		}
	}
	*uses = append(*uses, SynUse{Word: w, Alts: alts})
}
