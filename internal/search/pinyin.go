package search

import (
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/chenonestar/zhaozhao/internal/norm"
	"github.com/chenonestar/zhaozhao/internal/query"
	"github.com/chenonestar/zhaozhao/internal/store"
	pinyin "github.com/mozillazg/go-pinyin"
)

// 拼音搜文件名：只输入字母时，同时按拼音找文件名里的汉字。全拼（zhangsan）、首字母（zs）、混着写（zhangs、
// zhsan）都行，多音字的每种读音都算，最后一个字可以只输入一部分（边输入边搜）。文件名表放在内存里，
// 文件表变了（加入、删除、改名）后台重建。只匹配到汉字的才算（纯英文文件名正常搜索就能找到）。

const (
	maxPinyinHits   = 5000 // 拼音命中最多取多少个文件
	pinyinRefresh   = 30 * time.Second
	pinyinStepLimit = 4000 // 每个文件名最多试多少步（多音字很多的长文件名防止拖慢）
)

var pyArgs = pinyin.Args{Style: pinyin.Normal, Heteronym: true}

// readings 返回一个汉字的各种读音（不带声调；ü 写作 v，另加 u 的写法）。不是汉字时返回 nil。
// 常用汉字区（U+4E00～U+9FFF）第一次用时一次查好放进数组，其余的查到再记下。
var (
	pyCache   sync.Map // rune → []string
	pyTable   [][]string
	pyTableOK sync.Once
)

const pyLo, pyHi = 0x4E00, 0x9FFF

func readings(r rune) []string {
	if r >= pyLo && r <= pyHi {
		pyTableOK.Do(func() {
			t := make([][]string, pyHi-pyLo+1)
			for c := rune(pyLo); c <= pyHi; c++ {
				t[c-pyLo] = lookupReadings(c)
			}
			pyTable = t
		})
		return pyTable[r-pyLo]
	}
	if r < 0x80 {
		return nil
	}
	if v, ok := pyCache.Load(r); ok {
		return v.([]string)
	}
	out := lookupReadings(r)
	pyCache.Store(r, out)
	return out
}

func lookupReadings(r rune) []string {
	var out []string
	if norm.IsCJK(r) {
		for _, s := range pinyin.SinglePinyin(r, pyArgs) {
			out = appendUniq(out, s)
			if strings.Contains(s, "v") {
				out = appendUniq(out, strings.ReplaceAll(s, "v", "u"))
			}
		}
	}
	return out
}

func appendUniq(xs []string, s string) []string {
	for _, x := range xs {
		if x == s {
			return xs
		}
	}
	return append(xs, s)
}

// pinyinQuery 判断查询能不能按拼音搜文件名：整个查询只有字母（可以用空格、单引号隔开），2～40 个字母。
// 返回小写、去掉分隔的字母串；不能时返回空串。
func pinyinQuery(n query.Node) string {
	var terms []*query.Term
	switch t := n.(type) {
	case *query.Term:
		terms = []*query.Term{t}
	case *query.And:
		for _, c := range t.Items {
			x, ok := c.(*query.Term)
			if !ok {
				return ""
			}
			terms = append(terms, x)
		}
	default:
		return ""
	}
	var b strings.Builder
	for _, t := range terms {
		if t.Phrase || t.Fuzzy {
			return ""
		}
		for _, r := range t.Text {
			switch {
			case r >= 'a' && r <= 'z':
				b.WriteRune(r)
			case r >= 'A' && r <= 'Z':
				b.WriteRune(r + 32)
			case r == '\'':
			default:
				return ""
			}
		}
	}
	if b.Len() < 2 || b.Len() > 40 {
		return ""
	}
	return b.String()
}

type pyName struct {
	id int64
	rs []rune // 小写的文件名
}

// pyIndex 是内存里的文件名表（只有含汉字的文件名）。
type pyIndex struct {
	mu       sync.Mutex
	names    []pyName
	sig      [2]int64
	built    time.Time
	ready    bool
	building bool
}

// get 返回文件名表：第一次同步建立；文件表变了时后台重建（最多每 30 秒一次），这次先用旧的。
func (x *pyIndex) get(db *store.DB) []pyName {
	x.mu.Lock()
	defer x.mu.Unlock()
	if !x.ready {
		x.build(db)
		return x.names
	}
	if !x.building && time.Since(x.built) > pinyinRefresh {
		if n, mx, err := db.NameSig(); err == nil && [2]int64{n, mx} != x.sig {
			x.building = true
			go func() {
				x.mu.Lock()
				defer x.mu.Unlock()
				x.build(db)
				x.building = false
			}()
		} else {
			x.built = time.Now()
		}
	}
	return x.names
}

// build 重建文件名表（调用时持有锁）。
func (x *pyIndex) build(db *store.DB) {
	n, mx, err := db.NameSig()
	if err != nil {
		return
	}
	var names []pyName
	err = db.EachName(func(id int64, name string) {
		for _, r := range name {
			if norm.IsCJK(r) {
				names = append(names, pyName{id: id, rs: []rune(strings.ToLower(name))})
				return
			}
		}
	})
	if err != nil {
		return
	}
	x.names, x.sig, x.built, x.ready = names, [2]int64{n, mx}, time.Now(), true
}

// pyHit 是一个按拼音命中的文件名。
type pyHit struct {
	id   int64
	s, e int  // 命中的字（文件名里的字符下标）
	full bool // 每个字都按全拼对上（最后一个字可以只输入一部分）
}

// pinyinSearch 在文件名表里找按拼音命中 q 的文件（最多 maxPinyinHits 个，全拼对上的在前）。
func pinyinSearch(names []pyName, q string) []pyHit {
	var hits []pyHit
	for i := range names {
		if s, e, full, ok := pyMatch(names[i].rs, q); ok {
			hits = append(hits, pyHit{id: names[i].id, s: s, e: e, full: full})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].full && !hits[j].full })
	if len(hits) > maxPinyinHits {
		hits = hits[:maxPinyinHits]
	}
	return hits
}

// pyMatch 在 rs 里找按拼音对上 q 的一段（至少含一个汉字）：返回起止下标、是否全拼。
func pyMatch(rs []rune, q string) (s, e int, full, ok bool) {
	c0 := q[0]
	steps := 0
	for i, r := range rs {
		if !pyCanStart(r, c0) {
			continue
		}
		m := pyMatcher{rs: rs, q: q, steps: &steps}
		if end, f, ok := m.from(i, 0, true, false); ok {
			return i, end, f, true
		}
		if steps > pinyinStepLimit {
			break
		}
	}
	return 0, 0, false, false
}

// pyCanStart 粗筛：r 能不能对上以 c 开头的拼音或字母。
func pyCanStart(r rune, c byte) bool {
	if r < 0x80 {
		return byte(r) == c
	}
	for _, s := range readings(r) {
		if s[0] == c {
			return true
		}
	}
	return false
}

type pyMatcher struct {
	rs    []rune
	q     string
	steps *int
}

// from 从文件名第 i 个字、查询第 qi 个字母开始往下对。full：到这里为止都是全拼；han：已经对上过汉字。
func (m *pyMatcher) from(i, qi int, full, han bool) (end int, isFull bool, ok bool) {
	if qi == len(m.q) {
		return i, full, han
	}
	*m.steps++
	if i >= len(m.rs) || *m.steps > pinyinStepLimit {
		return 0, false, false
	}
	r, rest := m.rs[i], m.q[qi:]
	if ys := readings(r); len(ys) > 0 {
		// 先试全拼（结果更准），再试首字母（zh、ch、sh 可以写两个字母），最后一个字可以只输入一部分
		for _, y := range ys {
			if strings.HasPrefix(rest, y) {
				if end, f, ok := m.from(i+1, qi+len(y), full, true); ok {
					return end, f, true
				}
			}
		}
		for _, y := range ys {
			if len(rest) < len(y) && strings.HasPrefix(y, rest) {
				return i + 1, full && len(rest) > 1, true
			}
		}
		for _, y := range ys {
			if len(y) > 2 && (y[:2] == "zh" || y[:2] == "ch" || y[:2] == "sh") && strings.HasPrefix(rest, y[:2]) && len(rest) > 2 {
				if end, _, ok := m.from(i+1, qi+2, false, true); ok {
					return end, false, true
				}
			}
			if rest[0] == y[0] {
				if end, _, ok := m.from(i+1, qi+1, false, true); ok {
					return end, false, true
				}
			}
		}
		return 0, false, false
	}
	switch {
	case r < 0x80 && (unicode.IsLetter(r) || unicode.IsDigit(r)):
		if byte(r) == rest[0] {
			return m.from(i+1, qi+1, full, han)
		}
		return 0, false, false
	case qi > 0 && (unicode.IsSpace(r) || unicode.IsPunct(r)):
		return m.from(i+1, qi, full, han) // 中间的空格、标点跳过
	}
	return 0, false, false
}

// pinyinQuery 按设置判断这次搜索要不要按拼音搜文件名。
func (e *Engine) pinyinQuery(ast query.Node, p Params) string {
	if e.Pinyin == nil || p.Scope == "content" || !e.Pinyin() {
		return ""
	}
	return pinyinQuery(ast)
}

// pyMatchName 按拼音匹配一个文件名（下标按原文件名的字符算；小写后字符数变了的不标）。
func pyMatchName(name, q string) (s, e int, full, ok bool) {
	rs := []rune(strings.ToLower(name))
	if len(rs) != len([]rune(name)) {
		return 0, 0, false, false
	}
	return pyMatch(rs, q)
}

// addPinyin 把按拼音命中、还不在结果里的文件加进来，排在其他结果后面（全拼对上的在前）。
func (e *Engine) addPinyin(cands []*cand, q string) ([]*cand, error) {
	hits := pinyinSearch(e.py.get(e.DB), q)
	if len(hits) == 0 {
		return cands, nil
	}
	have := make(map[int64]bool, len(cands))
	for _, c := range cands {
		have[c.ID] = true
	}
	byID := map[int64]*pyHit{}
	var ids []int64
	for i := range hits {
		if !have[hits[i].id] {
			byID[hits[i].id] = &hits[i]
			ids = append(ids, hits[i].id)
		}
	}
	files, err := e.DB.FilesByIDs(ids)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		h := byID[f.ID]
		if len([]rune(f.Name)) != len([]rune(strings.ToLower(f.Name))) || h.e > len([]rune(f.Name)) {
			continue // 文件表重建前改过名：位置对不上了
		}
		c := &cand{Ranked: store.Ranked{File: f}, py: h}
		c.path, c.online, c.volLabel = e.Res.Display(&c.File)
		c.score = -2e6 - float64(h.s)
		if h.full {
			c.score += 1000
		}
		cands = append(cands, c)
	}
	return cands, nil
}
