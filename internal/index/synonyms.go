package index

import (
	"fmt"
	"strings"
	"sync"

	"github.com/chenonestar/zhaozhao/internal/synonym"
)

// synCache 缓存同义词表：设置（繁简归一、补充的词组、去掉的词对）不变时不重建。
type synCache struct {
	mu   sync.Mutex
	key  string
	dict *synonym.Dict
}

// Synonyms 返回搜索时自动带上的同义词表。
func (m *Manager) Synonyms() *synonym.Dict {
	c := m.Config()
	key := fmt.Sprintf("%v\x00%s\x00%s", c.Simplify, strings.Join(c.SynonymGroups, "\n"), strings.Join(c.SynonymBlock, "\n"))
	m.syn.mu.Lock()
	defer m.syn.mu.Unlock()
	if m.syn.dict == nil || m.syn.key != key {
		o := c.NormOptions()
		m.syn.dict = synonym.Build(o.String, c.SynonymGroups, c.SynonymBlock)
		m.syn.key = key
	}
	return m.syn.dict
}

// BlockSynonym 以后不再把 alt 当成 word 的同义词（两个方向都去掉），记在设置里。
func (m *Manager) BlockSynonym(word, alt string) error {
	word, alt = strings.TrimSpace(word), strings.TrimSpace(alt)
	if word == "" || alt == "" || strings.ContainsAny(word+alt, " \t\r\n") {
		return fmt.Errorf("词不对")
	}
	c := m.Config()
	pair := word + " " + alt
	for _, b := range c.SynonymBlock {
		if b == pair || b == alt+" "+word {
			return nil
		}
	}
	c.SynonymBlock = append(append([]string{}, c.SynonymBlock...), pair)
	return m.SetConfig(c)
}
