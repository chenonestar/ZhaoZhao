// Package synonym 提供搜索时自动带上的同义词：内置词库（取自《同义词词林扩展版》，见 tools/gen_synonyms.py），
// 加上用户在设置里补充的词组，减去用户去掉的词对。
package synonym

import (
	_ "embed"
	"strings"
	"unicode"
)

//go:embed cilin.txt
var builtin string

// MaxAlts 是一个词最多带上几个同义词：词林里一个词可能在几组里，全带上太多。
const MaxAlts = 10

// Dict 是归一化后的词 → 同义词。
type Dict struct {
	alts   map[string][]string
	maxLen int // 最长的词有几个字
}

// Build 生成词表。norm 把词归一化（与搜索一致：大小写、全半角、繁简）；custom 是用户补充的词组（每项一组，
// 词之间用空格、逗号或顿号分开）；block 是用户去掉的词对（每项两个词，空格分开），两个方向都去掉。
func Build(norm func(string) string, custom, block []string) *Dict {
	d := &Dict{alts: map[string][]string{}}
	blocked := map[[2]string]bool{}
	for _, b := range block {
		ws := Split(b)
		if len(ws) == 2 {
			x, y := norm(ws[0]), norm(ws[1])
			blocked[[2]string{x, y}], blocked[[2]string{y, x}] = true, true
		}
	}
	seen := map[[2]string]bool{}
	add := func(ws []string, limit int) {
		ks := make([]string, len(ws))
		for i, w := range ws {
			ks[i] = norm(w)
		}
		for _, k := range ks {
			if k == "" {
				continue
			}
			for j, x := range ws {
				pair := [2]string{k, ks[j]}
				if ks[j] == k || ks[j] == "" || blocked[pair] || seen[pair] || len(d.alts[k]) >= limit {
					continue
				}
				seen[pair] = true
				d.alts[k] = append(d.alts[k], x)
			}
			if n := len([]rune(k)); n > d.maxLen && len(d.alts[k]) > 0 {
				d.maxLen = n
			}
		}
	}
	// 用户补充的排在前面，不受个数限制（只防止写错把几百个词放进一组）
	for _, g := range custom {
		add(Split(g), 50)
	}
	for _, line := range strings.Split(builtin, "\n") {
		if line == "" || line[0] == '#' {
			continue
		}
		add(strings.Fields(line), MaxAlts)
	}
	return d
}

// Split 把一组词拆开：空格、逗号、顿号、分号都算分隔。
func Split(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(",，、;；|", r)
	})
}

// Lookup 返回归一化后的词 w 的同义词（没有时为 nil）。
func (d *Dict) Lookup(w string) []string {
	if d == nil {
		return nil
	}
	return d.alts[w]
}

// MaxLen 是词表里最长的词有几个字。
func (d *Dict) MaxLen() int {
	if d == nil {
		return 0
	}
	return d.maxLen
}

// Len 是有同义词的词数。
func (d *Dict) Len() int {
	if d == nil {
		return 0
	}
	return len(d.alts)
}
