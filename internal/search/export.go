package search

import (
	"context"
	"encoding/csv"
	"fmt"
	"io"
	"strings"
	"time"
)

// 导出搜索结果（F-RES-11）：最多导出 ExportMax 条；前 ExportSnippets 条带命中位置和摘要，
// 其余只有文件信息（逐个读文本太慢）。
const (
	ExportMax      = 100000
	ExportSnippets = 5000
)

// ExportInfo 是一次导出的统计。
type ExportInfo struct {
	Count int `json:"count"` // 导出的行数
	Total int `json:"total"` // 结果总数
	Lite  int `json:"lite"`  // 没有摘要的行数
}

// ExportCSV 执行查询并把结果按当前排序写成 CSV（UTF-8 带 BOM，Excel 可直接打开）。
func (e *Engine) ExportCSV(ctx context.Context, p Params, w io.Writer) (ExportInfo, error) {
	p.Offset, p.Limit, p.LiteFrom = 0, ExportMax, ExportSnippets
	resp, err := e.Search(ctx, p)
	if err != nil {
		return ExportInfo{}, err
	}
	if _, err := io.WriteString(w, "\xef\xbb\xbf"); err != nil {
		return ExportInfo{}, err
	}
	cw := csv.NewWriter(w)
	cw.UseCRLF = true
	_ = cw.Write([]string{"文件名", "路径", "扩展名", "大小（字节）", "修改时间", "命中数", "命中位置", "摘要", "内容相同的其他文件"})
	info := ExportInfo{Count: len(resp.Results), Total: resp.Total}
	for i, r := range resp.Results {
		mt := ""
		if r.MTime > 0 {
			mt = time.Unix(r.MTime, 0).Format("2006-01-02 15:04:05")
		}
		var locs, snips []string
		for _, s := range r.Snippets {
			if s.Loc != "" && !contains(locs, s.Loc) {
				locs = append(locs, s.Loc)
			}
			snips = append(snips, oneLine(s.Text))
		}
		hits := ""
		if r.Hits > 0 {
			hits = fmt.Sprint(r.Hits)
		}
		if i >= ExportSnippets {
			info.Lite++
		}
		if err := cw.Write([]string{r.Name, r.Path, r.Ext, fmt.Sprint(r.Size), mt, hits,
			strings.Join(locs, "；"), strings.Join(snips, " … "), strings.Join(r.Dups, "；")}); err != nil {
			return info, err
		}
	}
	cw.Flush()
	return info, cw.Error()
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// oneLine 把片段里的换行、制表符换成空格，便于在表格里查看。
func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.NewReplacer("\r", " ", "\n", " ", "\t", " ", "\f", " ").Replace(s)), " ")
}
