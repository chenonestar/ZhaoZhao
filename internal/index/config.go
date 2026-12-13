// Package index 负责索引的建立与维护：扫描、监听、调度、卷管理。
package index

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/chenonestar/zhaozhao/internal/extract"
	"github.com/chenonestar/zhaozhao/internal/norm"
)

// Config 是全局设置，保存为数据目录下的 config.json。
type Config struct {
	ExcludeDirNames []string `json:"excludeDirNames"` // 任意层级的目录名
	ExcludePrefixes []string `json:"excludePrefixes"` // 路径前缀
	ExcludeGlobs    []string `json:"excludeGlobs"`    // glob，匹配文件名或完整路径
	ExcludeExts     []string `json:"excludeExts"`     // 扩展名（不含点）

	MaxTextMB    int  `json:"maxTextMB"`    // 文本类文件大小上限
	MaxOtherMB   int  `json:"maxOtherMB"`   // 其他类型大小上限
	FollowLinks  bool `json:"followLinks"`  // 跟随符号链接和目录联接
	SniffUnknown bool `json:"sniffUnknown"` // 未知扩展名抽样判断是否为文本
	SkipCloud    bool `json:"skipCloud"`    // 跳过云盘仅在线文件

	Simplify bool `json:"simplify"` // 繁简体归一

	// SynonymGroups 是用户补充的同义词组，每项一组（词之间用空格、逗号或顿号分开），和内置词库一起用。
	SynonymGroups []string `json:"synonymGroups"`
	// SynonymBlock 是用户去掉的同义词对，每项两个词（空格分开）：搜其中一个时不再带上另一个。
	SynonymBlock []string `json:"synonymBlock"`
	// PinyinNames：只输入字母时同时按拼音搜文件名（全拼、首字母都行）。
	PinyinNames bool `json:"pinyinNames"`
	// OpenAtHit：打开文件时跳到预览里当前那处命中（PDF 跳页、Word/WPS 查找、Excel 选中单元格、PPT 跳到幻灯片、
	// 文本跳到行），做不到时普通打开并把命中的文字放进剪贴板。
	OpenAtHit bool `json:"openAtHit"`
	// OfficeImageOCR：也认 Word、Excel、PPT、WPS 文件里的图片（扫描件、截图）。有够大的图的文件，文字先进索引，
	// 再排到 OCR 队列认图片里的字（要开着 OCR）。
	OfficeImageOCR bool `json:"officeImageOCR"`

	Workers       int  `json:"workers"`       // 提取并发数，0 表示 CPU 核心数的一半
	TimeoutSec    int  `json:"timeoutSec"`    // 单文件提取超时
	LegacyWorkers int  `json:"legacyWorkers"` // 老格式转换并发数
	LegacyLOOnly  bool `json:"legacyLOOnly"`  // 老格式只用 LibreOffice 转换，不用内置解析（排查问题用）
	OCREnabled    bool `json:"ocrEnabled"`    // OCR 总开关
	OCRWorkers    int  `json:"ocrWorkers"`    // OCR 进程数，0 表示自动（实测选择进程数和每个进程的线程数）
	// OCRModel 是认字模型：空为自动（新模型 PP-OCRv6 small 普通版；它在这台电脑上用不了时用组件自带的），
	// 或 v6、v6q（量化版）、v4（组件自带的旧模型）、win（Windows 自带的 OCR，实验）。
	OCRModel string `json:"ocrModel,omitempty"`
	// OCRFastFirst：先快后准。没识别过的文件先用 Windows 自带的 OCR 识别（快约 5 倍，先能搜起来），OCR 队列全部
	// 做完后，再把这些文件用认字模型（OCRModel）重新识别、替换掉。只在有 Windows 中文识别语言、认字模型不是
	// Windows 自带 OCR 时起作用。
	OCRFastFirst bool `json:"ocrFastFirst,omitempty"`
	// OCRSmallText：小字多的扫描件，每页找文字都用大图（2048 像素，平常只有比 A4 大的页用）。0.2.13 某位用户 F 盘
	// 的 OCR 引擎对比：A4 表格、表单上的小字缩小后找不到，每页都用大图多认出约四分之一的字（多出的判断为真内容），
	// 每页慢约一半；普通文件（Z 盘）只多认出 1%，却慢六成，所以默认不开。
	OCRSmallText bool `json:"ocrSmallText,omitempty"`
	// SlowWhenActive：用户正在用电脑时放慢建索引：OCR 只用一半核心，普通文件每处理完一个停一下。
	// 默认关：子进程本来就是低优先级，用户的程序优先。0.2.5 时只管 OCR，沿用当时的设置名。
	SlowWhenActive    bool `json:"ocrHalfWhenActive"`
	NetworkScanMin    int  `json:"networkScanMin"`  // 网络盘定时扫描间隔（分钟）
	NetworkReadConc   int  `json:"networkReadConc"` // 网络盘读取并发数
	PauseOnBattery    bool `json:"pauseOnBattery"`  // 使用电池时暂停 OCR 和格式转换
	KeepAwake         bool `json:"keepAwake"`       // 建立索引期间不让电脑自动睡眠（接通电源时）
	ContainerMaxDepth int  `json:"containerMaxDepth"`
	ArchiveMaxMB      int  `json:"archiveMaxMB"`    // 单个压缩包解压总量上限
	ArchiveMaxRatio   int  `json:"archiveMaxRatio"` // 单个内部文件压缩比上限

	AutoDeleteDays int `json:"autoDeleteDays"` // 超过 N 天未接入则删除卷索引，0 关闭

	Hotkey string `json:"hotkey"` // 全局快捷键，如 Ctrl+Alt+Space；空表示不使用（默认）

	LogLevel string `json:"logLevel"` // 日志详细程度：detail（详细）或 normal（普通）

	Version int `json:"configVersion"` // 设置文件格式版本，用于升级旧设置
}

// configVersion 是当前设置文件格式版本。
//   - 2：OCR 并发数改为自动（0）；默认不使用全局快捷键；增加日志详细程度。
//   - 3：OCR 自动时按实测选择进程数和线程数；以前手动设的 OCR 并发数改回自动（开得多反而慢）。
const configVersion = 3

// migrate 把旧版本保存的设置升级到当前版本：旧版本把当时的默认值原样写进了文件，
// 这些值在新版本里有了更好的默认（自动），不升级的话用户永远用不上。
func (c Config) migrate() Config {
	if c.Version < 2 {
		if c.OCRWorkers == 1 {
			c.OCRWorkers = 0
		}
		if strings.EqualFold(strings.ReplaceAll(c.Hotkey, " ", ""), "Ctrl+Alt+F") {
			c.Hotkey = "" // 与 QQ 冲突
		}
		if c.LogLevel == "" {
			c.LogLevel = "detail"
		}
	}
	if c.Version < 3 {
		c.OCRWorkers = 0
	}
	c.Version = configVersion
	return c
}

func (c Config) legacyWorkers() int {
	if c.LegacyWorkers > 0 {
		return c.LegacyWorkers
	}
	return 2
}

func (c Config) netConc() int {
	if c.NetworkReadConc > 0 {
		return c.NetworkReadConc
	}
	return 2
}

// Verbose 说明是否记录详细日志。
func (c Config) Verbose() bool { return c.LogLevel != "normal" }

// normalized 把列表字段的 nil 换成空列表：JSON 里的 null 会让界面崩溃。
func (c Config) normalized() Config {
	for _, p := range []*[]string{&c.ExcludeDirNames, &c.ExcludePrefixes, &c.ExcludeGlobs, &c.ExcludeExts, &c.SynonymGroups, &c.SynonymBlock} {
		if *p == nil {
			*p = []string{}
		}
	}
	return c
}

// DefaultConfig 返回默认设置，dataDir 会被加入排除列表（软件自身的数据目录）。
func DefaultConfig(dataDir string) Config {
	c := Config{
		ExcludeDirNames:   []string{"node_modules", ".git", ".svn", ".hg", "__pycache__", ".venv", "$Recycle.Bin", "System Volume Information", "$RECYCLE.BIN"},
		ExcludePrefixes:   defaultPrefixes(),
		ExcludeExts:       []string{},
		ExcludeGlobs:      []string{},
		SynonymGroups:     []string{},
		SynonymBlock:      []string{},
		MaxTextMB:         100,
		MaxOtherMB:        200,
		SniffUnknown:      true,
		SkipCloud:         true,
		Simplify:          true,
		PinyinNames:       true,
		OpenAtHit:         true,
		OfficeImageOCR:    true,
		TimeoutSec:        60,
		LegacyWorkers:     2,
		OCREnabled:        true,
		OCRWorkers:        0,
		NetworkScanMin:    60,
		NetworkReadConc:   2,
		PauseOnBattery:    true,
		KeepAwake:         true,
		ContainerMaxDepth: 3,
		ArchiveMaxMB:      2048,
		ArchiveMaxRatio:   100,
		LogLevel:          "detail", // 问题排查期间默认详细；稳定后改为 normal
		Version:           configVersion,
	}
	if dataDir != "" {
		c.ExcludePrefixes = append(c.ExcludePrefixes, dataDir)
	}
	return c
}

func defaultPrefixes() []string {
	var p []string
	if runtime.GOOS == "windows" {
		p = append(p, `C:\Windows`, `C:\Program Files`, `C:\Program Files (x86)`, `C:\ProgramData`)
		if l := os.Getenv("LOCALAPPDATA"); l != "" {
			p = append(p, filepath.Join(l, "Temp"))
		}
		for _, f := range []string{"pagefile.sys", "hiberfil.sys", "swapfile.sys"} {
			p = append(p, `C:\`+f)
		}
	} else {
		p = append(p, "/proc", "/sys", "/dev", "/run")
	}
	return p
}

// OSExclusions 在配置的排除前缀之外，补上与卷无关的系统文件名（各盘根目录下）。
var systemFiles = map[string]bool{"pagefile.sys": true, "hiberfil.sys": true, "swapfile.sys": true}

// Simplified 返回当前归一化选项。
func (c Config) NormOptions() norm.Options { return norm.Options{Simplify: c.Simplify} }

func (c Config) workers() int {
	if c.Workers > 0 {
		return c.Workers
	}
	n := runtime.NumCPU() / 2
	if n < 1 {
		n = 1
	}
	return n
}

// RootOpts 是索引根自己的设置（F-IDX-02），为空则使用全局设置。
type RootOpts struct {
	IncludeExts  []string `json:"includeExts,omitempty"`  // 只索引这些类型的内容，空表示不限
	ExcludeGlobs []string `json:"excludeGlobs,omitempty"` // 追加排除规则
	FollowLinks  *bool    `json:"followLinks,omitempty"`
	OCR          *bool    `json:"ocr,omitempty"` // 图片 OCR 开关
}

func parseRootOpts(raw json.RawMessage) RootOpts {
	var o RootOpts
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &o)
	}
	return o
}

// Rules 是编译后的排除规则。
type Rules struct {
	dirNames map[string]bool
	prefixes []string
	globs    []string
	exts     map[string]bool
	include  map[string]bool
}

func normPath(p string) string {
	p = strings.ToLower(filepath.Clean(p))
	return strings.TrimRight(p, `\/`)
}

func newRules(c Config, o RootOpts) *Rules {
	r := &Rules{dirNames: map[string]bool{}, exts: map[string]bool{}}
	for _, n := range c.ExcludeDirNames {
		r.dirNames[strings.ToLower(n)] = true
	}
	for _, p := range c.ExcludePrefixes {
		if p != "" {
			r.prefixes = append(r.prefixes, normPath(os.ExpandEnv(p)))
		}
	}
	r.globs = append(append([]string{}, c.ExcludeGlobs...), o.ExcludeGlobs...)
	for _, e := range c.ExcludeExts {
		r.exts[strings.ToLower(strings.TrimPrefix(e, "."))] = true
	}
	if len(o.IncludeExts) > 0 {
		r.include = map[string]bool{}
		for _, e := range o.IncludeExts {
			r.include[strings.ToLower(strings.TrimPrefix(e, "."))] = true
		}
	}
	return r
}

func (r *Rules) underPrefix(abs string) bool {
	n := normPath(abs)
	for _, p := range r.prefixes {
		if n == p || strings.HasPrefix(n, p+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func (r *Rules) globMatch(abs, name string) bool {
	for _, g := range r.globs {
		if ok, _ := filepath.Match(strings.ToLower(g), strings.ToLower(name)); ok {
			return true
		}
		if ok, _ := filepath.Match(strings.ToLower(g), strings.ToLower(abs)); ok {
			return true
		}
	}
	return false
}

// SkipDir 判断整个目录是否排除。
func (r *Rules) SkipDir(abs, name string) bool {
	return r.dirNames[strings.ToLower(name)] || r.underPrefix(abs) || r.globMatch(abs, name)
}

// SkipFile 判断文件是否完全排除（连文件名也不索引）。
func (r *Rules) SkipFile(abs, name, ext string) bool {
	if systemFiles[strings.ToLower(name)] {
		return true
	}
	return r.exts[ext] || r.underPrefix(abs) || r.globMatch(abs, name)
}

// ContentAllowed 判断文件内容是否应提取（索引根可限定类型，F-IDX-02）。
func (r *Rules) ContentAllowed(ext string) bool {
	return r.include == nil || r.include[ext]
}

// 文件大小上限判断（F-IDX-06）：文本类默认 100 MB，其他 200 MB。Outlook 数据文件不限（常有几 GB，
// 里面每封邮件、每个附件各自受限）。
func (c Config) sizeLimit(ext string) int64 {
	if extract.IsMailStore(ext) {
		return 1 << 62
	}
	k := extract.KindOf(ext)
	mb := c.MaxOtherMB
	if k == extract.KindText || k == extract.KindCode || k == extract.KindOther {
		mb = c.MaxTextMB
	}
	return int64(mb) << 20
}

// configDiff 列出两份设置的不同之处（写日志用）。
func configDiff(a, b Config) string {
	var ma, mb map[string]any
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	_ = json.Unmarshal(ja, &ma)
	_ = json.Unmarshal(jb, &mb)
	var keys []string
	for k := range mb {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []string
	for _, k := range keys {
		x, _ := json.Marshal(ma[k])
		y, _ := json.Marshal(mb[k])
		if string(x) != string(y) {
			out = append(out, fmt.Sprintf("%s %s → %s", k, x, y))
		}
	}
	return strings.Join(out, "；")
}
