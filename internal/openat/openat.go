// Package openat 决定「打开到命中位置」（F-RES-09）怎么做：按文件类型和这台电脑上打开它的默认程序，
// 选用命令行参数（PDF 跳页、文本跳到行）或 Office/WPS 的自动化接口（Word 查找、Excel 选中单元格、
// PPT 跳到幻灯片）。做不到的普通打开，并把关键词放进剪贴板（由调用方处理）。
package openat

import (
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Hit 是要跳到的那处命中（由界面从预览里取）。
type Hit struct {
	Text string `json:"text"` // 命中的原文
	Loc  string `json:"loc"`  // 位置标记，如「第3页」「Sheet1!B2」「幻灯片 5」
	Nth  int    `json:"nth"`  // 同样的文字在它前面出现过几次（Word 里查找第几处）
	Line int    `json:"line"` // 在提取出的文本里是第几行（从 1 开始）
}

// How 是打开方式。
type How int

const (
	Plain  How = iota // 普通打开，关键词放进剪贴板
	Run               // 用默认程序加命令行参数打开（Exe、Args）
	Script            // 运行 PowerShell 脚本调用 Office/WPS 的自动化接口（Script、Env）
)

// Plan 是决定好的打开方式。
type Plan struct {
	How    How
	Exe    string
	Args   []string
	Script string            // PowerShell 脚本
	Env    map[string]string // 传给脚本的参数（放在环境变量里，不拼进命令行）
	App    string            // 程序名，用于提示，如「Word」「WPS 文字」「Acrobat」
	Note   string            // 给用户看的说明，如「跳到第 3 页」
}

var (
	rePage  = regexp.MustCompile(`^第(\d+)页`)
	reSlide = regexp.MustCompile(`^幻灯片 (\d+)`)
	reCell  = regexp.MustCompile(`^(.+)!([A-Z]{1,3}[0-9]{1,7})(（批注）)?$`)
	reSheet = regexp.MustCompile(`^(.+)（批注或文本框）$`)
	reImage = regexp.MustCompile(`(^| )图片( \d+)?$`)
)

// InImage 说明命中的文字是从文件里的图片上认出来的（位置标记「图片 3」「幻灯片 5 图片」「Sheet1 图片」）：
// 在打开的程序里查找不到。
func (h Hit) InImage() bool { return reImage.MatchString(h.Loc) }

// Page 从位置标记里取页码（PDF），没有时为 0。
func (h Hit) Page() int { return atoiMatch(rePage, h.Loc) }

// Slide 从位置标记里取幻灯片序号，没有时为 0。
func (h Hit) Slide() int { return atoiMatch(reSlide, h.Loc) }

// Cell 从位置标记里取工作表名和单元格（单元格可能为空）。
func (h Hit) Cell() (sheet, cell string) {
	if m := reCell.FindStringSubmatch(h.Loc); m != nil {
		return m[1], m[2]
	}
	if m := reSheet.FindStringSubmatch(h.Loc); m != nil {
		return m[1], ""
	}
	return "", ""
}

func atoiMatch(re *regexp.Regexp, s string) int {
	if m := re.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n
	}
	return 0
}

var (
	wordExts  = set("doc", "docx", "docm", "dot", "dotx", "dotm", "rtf", "wps", "wpt", "odt")
	sheetExts = set("xls", "xlsx", "xlsm", "xlt", "xltx", "xltm", "et", "ett", "ods", "csv")
	slideExts = set("ppt", "pptx", "pptm", "pps", "ppsx", "ppsm", "pot", "potx", "potm", "dps", "dpt", "odp")
)

func set(xs ...string) map[string]bool {
	m := map[string]bool{}
	for _, x := range xs {
		m[x] = true
	}
	return m
}

// Decide 决定怎么打开 path（扩展名 ext，不含点）并跳到 h。app 是这台电脑上打开这类文件的默认程序
// （完整路径，取不到时为空）；textLike 表示是按行提取的文本文件（可以跳到行）。
func Decide(path, ext, app string, textLike bool, h Hit) Plan {
	ext = strings.ToLower(ext)
	exe := strings.ToLower(filepath.Base(strings.ReplaceAll(app, `\`, "/")))
	wps := isWPS(app)
	plain := Plan{How: Plain}
	if h.InImage() && !(slideExts[ext] && h.Slide() > 0) {
		return plain // 图片上的字：普通打开（打开后的说明见 openAt）
	}
	switch {
	case ext == "pdf":
		return decidePDF(path, app, exe, h)
	case wordExts[ext] && h.Text != "":
		switch {
		case exe == "winword.exe":
			return scriptPlan(wordScript, "Word", "Word.Application", path, h, "找到「"+short(h.Text)+"」")
		case wps:
			return scriptPlan(wordScript, "WPS 文字", "KWps.Application", path, h, "找到「"+short(h.Text)+"」")
		}
	case sheetExts[ext]:
		sheet, cell := h.Cell()
		note := ""
		switch {
		case cell != "":
			note = "选中 " + sheet + "!" + cell
		case h.Text != "":
			note = "找到「" + short(h.Text) + "」"
		default:
			return plain
		}
		switch {
		case exe == "excel.exe":
			return scriptPlan(excelScript, "Excel", "Excel.Application", path, h, note)
		case wps:
			return scriptPlan(excelScript, "WPS 表格", "KET.Application", path, h, note)
		case textLike && h.Line > 0: // csv 用文本编辑器打开
			return decideText(path, app, exe, h.Line)
		}
	case slideExts[ext] && h.Slide() > 0:
		note := "跳到第 " + strconv.Itoa(h.Slide()) + " 张幻灯片"
		switch {
		case exe == "powerpnt.exe":
			return scriptPlan(pptScript, "PowerPoint", "PowerPoint.Application", path, h, note)
		case wps:
			return scriptPlan(pptScript, "WPS 演示", "KWPP.Application", path, h, note)
		}
	case textLike && h.Line > 0:
		return decideText(path, app, exe, h.Line)
	}
	return plain
}

func isWPS(app string) bool {
	a := strings.ToLower(app)
	if a == "" {
		return false
	}
	b := filepath.Base(strings.ReplaceAll(a, `\`, "/"))
	return b == "wps.exe" || b == "et.exe" || b == "wpp.exe" || b == "ksolaunch.exe" || strings.Contains(a, "kingsoft") || strings.Contains(a, "wps office")
}

func short(s string) string {
	rs := []rune(strings.TrimSpace(s))
	if len(rs) > 20 {
		return string(rs[:20]) + "…"
	}
	return string(rs)
}

func scriptPlan(script, appName, progID, path string, h Hit, note string) Plan {
	sheet, cell := h.Cell()
	return Plan{How: Script, Script: script, App: appName, Note: note, Env: map[string]string{
		"ZZ_PROGID": progID, "ZZ_FILE": path, "ZZ_TEXT": strings.TrimSpace(h.Text), "ZZ_NTH": strconv.Itoa(max(h.Nth, 0)),
		"ZZ_SHEET": sheet, "ZZ_CELL": cell, "ZZ_SLIDE": strconv.Itoa(h.Slide()),
	}}
}

func decidePDF(path, app, exe string, h Hit) Plan {
	page := h.Page()
	if page <= 0 || app == "" {
		return Plan{How: Plain}
	}
	p := strconv.Itoa(page)
	note := "跳到第 " + p + " 页"
	switch exe {
	case "acrobat.exe", "acrord32.exe":
		return Plan{How: Run, Exe: app, Args: []string{"/A", "page=" + p, path}, App: "Acrobat", Note: note}
	case "foxitpdfreader.exe", "foxitreader.exe", "foxitphantompdf.exe", "foxitpdfeditor.exe":
		return Plan{How: Run, Exe: app, Args: []string{"/A", "page=" + p, path}, App: "福昕阅读器", Note: note}
	case "sumatrapdf.exe":
		return Plan{How: Run, Exe: app, Args: []string{"-page", p, path}, App: "SumatraPDF", Note: note}
	case "msedge.exe":
		return Plan{How: Run, Exe: app, Args: []string{FileURL(path) + "#page=" + p}, App: "Edge", Note: note}
	case "chrome.exe":
		return Plan{How: Run, Exe: app, Args: []string{FileURL(path) + "#page=" + p}, App: "Chrome", Note: note}
	case "firefox.exe":
		frag := "#page=" + p
		if t := strings.TrimSpace(h.Text); t != "" {
			frag += "&search=" + url.QueryEscape(t)
		}
		return Plan{How: Run, Exe: app, Args: []string{FileURL(path) + frag}, App: "Firefox", Note: note}
	}
	return Plan{How: Plain}
}

func decideText(path, app, exe string, line int) Plan {
	l := strconv.Itoa(line)
	note := "跳到第 " + l + " 行"
	switch exe {
	case "notepad++.exe":
		return Plan{How: Run, Exe: app, Args: []string{"-n" + l, path}, App: "Notepad++", Note: note}
	case "code.exe":
		return Plan{How: Run, Exe: app, Args: []string{"-g", path + ":" + l}, App: "VS Code", Note: note}
	case "sublime_text.exe", "subl.exe":
		return Plan{How: Run, Exe: app, Args: []string{path + ":" + l}, App: "Sublime Text", Note: note}
	case "notepad2.exe", "notepad3.exe":
		return Plan{How: Run, Exe: app, Args: []string{"/g", l, path}, App: strings.TrimSuffix(exe, ".exe"), Note: note}
	case "emeditor.exe":
		return Plan{How: Run, Exe: app, Args: []string{"/l", l, path}, App: "EmEditor", Note: note}
	}
	return Plan{How: Plain}
}

// FileURL 把 Windows 路径换成 file: 网址（含 UNC 路径 \\server\share\a.pdf → file://server/share/a.pdf）。
func FileURL(p string) string {
	s := strings.ReplaceAll(p, `\`, "/")
	u := url.URL{Scheme: "file"}
	if strings.HasPrefix(s, "//") {
		rest := strings.TrimPrefix(s, "//")
		host, path, _ := strings.Cut(rest, "/")
		u.Host, u.Path = host, "/"+path
	} else {
		if !strings.HasPrefix(s, "/") {
			s = "/" + s
		}
		u.Path = s
	}
	return u.String()
}
