package extract

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	pst "github.com/mooijtech/go-pst/v6/pkg"
)

// Outlook 数据文件（.pst 个人文件夹、.ost 脱机缓存）：每封邮件（连同所在文件夹）和每个附件都是一个子项，和 mbox
// 一样。用 go-pst 读文件结构（B 树、Heap-on-Node、属性表），属性自己读：库把 ANSI 格式（Outlook 2002 及以前）
// 的字符串一律当 UTF-8 解，中文会乱码，文件夹名读不出时整个子树都丢；读邮件时还会往标准输出打印信息。
// 支持 ANSI、Unicode 格式，不加密或「可压缩加密」（Outlook 默认）；「高度加密」的读不了。

const (
	maxPSTBody   = 64 << 20 // 正文（文字、网页、RTF）最多读这么大
	maxPSTFolder = 64       // 文件夹嵌套最多这么深
)

// 邮件属性（[MS-OXPROPS]）
const (
	propMessageClass   = 0x001A
	propSubject        = 0x0037
	propSubmitTime     = 0x0039
	propSenderName     = 0x0C1A
	propSenderEmail    = 0x0C1F
	propDisplayCc      = 0x0E03
	propDisplayTo      = 0x0E04
	propDeliveryTime   = 0x0E06
	propBody           = 0x1000
	propRTFCompressed  = 0x1009
	propBodyHTML       = 0x1013
	propDisplayName    = 0x3001
	propCreationTime   = 0x3007
	propAttachData     = 0x3701
	propAttachFilename = 0x3704
	propAttachMethod   = 0x3705
	propAttachLongName = 0x3707
	propInternetCPID   = 0x3FDE
	propMessageCP      = 0x3FFD
	propSenderSMTP     = 0x5D01
	propContentCount   = 0x3602
	propSubfolders     = 0x360A
	propLTPRowID       = 0x67F2
)

// ErrMailStoreLocked：Outlook 正开着这个数据文件（独占），读不了。
var ErrMailStoreLocked = errors.New("Outlook 正在使用这个文件（关掉 Outlook 后会自动再试）")

// pstProps 读一个属性表里的属性。cp 是 ANSI 字符串的代码页（0 为不知道）。
type pstProps struct {
	pc *pst.PropertyContext
	ld []pst.LocalDescriptor
	cp int
}

func (p pstProps) reader(id uint16) (pst.PropertyReader, bool) {
	if p.pc == nil {
		return pst.PropertyReader{}, false
	}
	r, err := p.pc.GetPropertyReader(id, p.ld)
	return r, err == nil
}

// pstBytes 读出属性的数据（最多 max 字节，超过时为空）。
func pstBytes(r pst.PropertyReader, max int64) []byte {
	if r.HeapOnNodeReader == nil {
		return r.Property.Data
	}
	n := r.Size()
	if n <= 0 || n > max {
		return nil
	}
	b := make([]byte, n)
	if _, err := r.ReadAt(b, 0); err != nil {
		return nil
	}
	return b
}

func (p pstProps) str(id uint16) string {
	r, ok := p.reader(id)
	if !ok {
		return ""
	}
	return pstString(r, p.cp, maxPSTBody)
}

// pstString 按类型解出字符串属性：Unicode 的是 UTF-16LE，ANSI 的按代码页解。
func pstString(r pst.PropertyReader, cp int, max int64) string {
	switch r.Property.Type {
	case pst.PropertyTypeString:
		b := pstBytes(r, max)
		return strings.TrimRight(decodeUTF16(b, false), "\x00")
	case pst.PropertyTypeString8:
		return decodeCodepage(bytes.TrimRight(pstBytes(r, max), "\x00"), cp)
	}
	return ""
}

func (p pstProps) bin(id uint16, max int64) []byte {
	r, ok := p.reader(id)
	if !ok {
		return nil
	}
	return pstBytes(r, max)
}

func (p pstProps) i32(id uint16) int {
	r, ok := p.reader(id)
	if !ok {
		return 0
	}
	n, err := r.GetInteger32()
	if err != nil {
		return 0
	}
	return int(n)
}

func (p pstProps) date(id uint16) time.Time {
	r, ok := p.reader(id)
	if !ok || r.Property.Type != pst.PropertyTypeTime {
		return time.Time{}
	}
	ns, err := r.GetDate()
	if err != nil || ns <= 0 {
		return time.Time{}
	}
	return time.Unix(0, ns)
}

// decodeCodepage 按 Windows 代码页解 ANSI 字符串；不知道代码页时自动判断（UTF-8、GBK 等）。
func decodeCodepage(b []byte, cp int) string {
	if len(b) == 0 {
		return ""
	}
	ascii := true
	for _, c := range b {
		if c >= 0x80 {
			ascii = false
			break
		}
	}
	switch {
	case ascii:
		return string(b)
	case cp == 65001 || (cp == 0 && utf8.Valid(b)):
		return strings.ToValidUTF8(string(b), "")
	case cp != 0:
		if d := rtfDecoder(cp); d != nil {
			if s, err := d.Bytes(b); err == nil {
				return string(s)
			}
		}
	}
	return DecodeText(b)
}

// pstOpen 打开 Outlook 数据文件。go-pst 遇到不支持的格式会 panic，这里转成错误。出错时关掉文件（f 不能是命名
// 返回值：return nil, ... 会先把它清空，延迟函数就关不到了）。
func pstOpen(p string) (_ *os.File, _ *pst.File, err error) {
	f, err := os.Open(p)
	if err != nil {
		if IsSharingViolation(err) {
			return nil, nil, ErrMailStoreLocked
		}
		return nil, nil, err
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("无法读取 Outlook 数据文件: %v", r)
		}
		if err != nil {
			f.Close()
		}
	}()
	pf, err := pst.New(f)
	if err != nil {
		return nil, nil, pstErr(err)
	}
	return f, pf, nil
}

func pstErr(err error) error {
	switch {
	case errors.Is(err, pst.ErrFileSignatureInvalid):
		return errors.New("不是有效的 Outlook 数据文件")
	case errors.Is(err, pst.ErrEncryptionTypeUnsupported):
		return errors.New("Outlook 数据文件用了「高度加密」，读不了")
	case errors.Is(err, pst.ErrFormatTypeUnsupported):
		return errors.New("Outlook 数据文件的格式不支持")
	}
	return fmt.Errorf("无法读取 Outlook 数据文件: %v", err)
}

// pstFolder 是一个文件夹：编号、名称、有没有子文件夹。
type pstFolder struct {
	id   pst.Identifier
	name string
	subs bool
}

// pstSubfolders 列出子文件夹（库的 GetSubFolders 在 ANSI 格式下读不出文件夹名，整个子树都丢）。
func pstSubfolders(pf *pst.File, parent pst.Identifier, cp int) []pstFolder {
	f := pst.Folder{Identifier: parent, File: pf, HasSubFolders: true}
	tc, err := f.GetSubFoldersTableContext()
	if err != nil {
		return nil
	}
	var out []pstFolder
	for _, row := range tc.Properties {
		var sf pstFolder
		for _, prop := range row {
			r, err := tc.GetPropertyReader(prop)
			if err != nil {
				continue
			}
			switch prop.ID {
			case propDisplayName:
				sf.name = pstString(r, cp, 4096)
			case propLTPRowID:
				if n, err := r.GetInteger32(); err == nil {
					sf.id = pst.Identifier(n)
				}
			case propSubfolders:
				sf.subs, _ = r.GetBoolean()
			}
		}
		if sf.id != 0 {
			out = append(out, sf)
		}
	}
	return out
}

// pstMessageIDs 列出文件夹里的邮件编号。
func pstMessageIDs(pf *pst.File, folder pst.Identifier) []pst.Identifier {
	f := pst.Folder{Identifier: folder, File: pf}
	tc, err := f.GetMessageTableContext()
	if err != nil {
		return nil
	}
	var out []pst.Identifier
	for _, row := range tc.Properties {
		for _, prop := range row {
			r, err := tc.GetPropertyReader(prop)
			if err != nil {
				continue
			}
			if n, err := r.GetInteger32(); err == nil {
				out = append(out, pst.Identifier(n))
			}
		}
	}
	return out
}

// pstMessage 读一封邮件的属性表（库的 GetMessage 还会解析成固定结构、打印信息，这里不需要）。
func pstMessage(pf *pst.File, id pst.Identifier) (*pst.Message, error) {
	if id.GetType() != pst.IdentifierTypeNormalMessage {
		return nil, pst.ErrMessageIdentifierTypeInvalid
	}
	node, err := pf.GetNodeBTreeNode(id)
	if err != nil {
		return nil, err
	}
	data, err := pf.GetBlockBTreeNode(node.DataIdentifier)
	if err != nil {
		return nil, err
	}
	hon, err := pf.GetHeapOnNode(data)
	if err != nil {
		return nil, err
	}
	ld, err := pf.GetLocalDescriptors(node)
	if err != nil {
		return nil, err
	}
	pc, err := pf.GetPropertyContext(hon)
	if err != nil {
		return nil, err
	}
	return &pst.Message{File: pf, Identifier: id, PropertyContext: pc, LocalDescriptors: ld}, nil
}

// pstMail 把一封邮件读成 mailInfo（主题、发件人、收件人、时间、正文、附件）。
func pstMail(msg *pst.Message) *mailInfo {
	p := pstProps{pc: msg.PropertyContext, ld: msg.LocalDescriptors}
	if p.cp = p.i32(propMessageCP); p.cp == 0 {
		p.cp = p.i32(propInternetCPID)
	}
	mi := &mailInfo{subject: pstSubject(p.str(propSubject)), to: p.str(propDisplayTo), cc: p.str(propDisplayCc)}
	mi.from = p.str(propSenderName)
	addr := p.str(propSenderSMTP)
	if addr == "" {
		if a := p.str(propSenderEmail); strings.Contains(a, "@") {
			addr = a
		}
	}
	switch {
	case mi.from == "":
		mi.from = addr
	case addr != "" && !strings.Contains(mi.from, addr):
		mi.from += " <" + addr + ">"
	}
	for _, id := range []uint16{propSubmitTime, propDeliveryTime, propCreationTime} {
		if mi.date = p.date(id); !mi.date.IsZero() {
			break
		}
	}
	body := p.str(propBody)
	if strings.TrimSpace(body) == "" {
		if h := p.bin(propBodyHTML, maxPSTBody); len(h) > 0 {
			body = htmlText(h)
		}
	}
	if strings.TrimSpace(body) == "" {
		if r := p.bin(propRTFCompressed, maxPSTBody); len(r) > 0 {
			if raw := decompressRTF(r); raw != nil {
				body = rtfText(raw)
			}
		}
	}
	text := strings.TrimSpace(mi.subject + "\n" + plainText(body))
	if len(text) > maxTextPerMail {
		text = strings.ToValidUTF8(text[:maxTextPerMail], "")
	}
	mi.text = text
	mi.attachments = pstAttachments(msg, p.cp)
	return mi
}

// pstSubject 去掉主题开头的前缀标记：\x01 加一个字符（前缀「RE: 」等的长度）。
func pstSubject(s string) string {
	if strings.HasPrefix(s, "\x01") {
		if rs := []rune(s); len(rs) >= 2 {
			return string(rs[2:])
		}
	}
	return s
}

// decompressRTF 解开压缩的 RTF 正文（[MS-OXRTFCP]）；数据不对时返回空。
func decompressRTF(b []byte) (out []byte) {
	if len(b) < 16 || int64(binary.LittleEndian.Uint32(b[4:])) > maxPSTBody {
		return nil
	}
	defer func() {
		if recover() != nil {
			out = nil
		}
	}()
	s, err := pst.NewRTFDecoder().Decode(b)
	if err != nil {
		return nil
	}
	return []byte(s)
}

// pstAttachments 读出邮件的附件（作为附件嵌入的邮件跳过）。
func pstAttachments(msg *pst.Message, cp int) (out []*attachment) {
	defer func() {
		if recover() != nil {
			out = nil
		}
	}()
	tc, err := msg.GetAttachmentTableContext()
	if err != nil {
		return nil
	}
	for _, row := range tc.Properties {
		var hnid pst.Identifier
		for _, prop := range row {
			if r, err := tc.GetPropertyReader(prop); err == nil {
				if n, err := r.GetInteger32(); err == nil {
					hnid = pst.Identifier(n)
				}
			}
		}
		if hnid == 0 {
			continue
		}
		desc, err := pst.FindLocalDescriptor(hnid, msg.LocalDescriptors)
		if err != nil {
			continue
		}
		lds, err := msg.File.GetLocalDescriptorsFromIdentifier(desc.LocalDescriptorsIdentifier)
		if err != nil {
			continue
		}
		hon, err := msg.File.GetHeapOnNodeFromLocalDescriptor(desc)
		if err != nil {
			continue
		}
		pc, err := msg.File.GetPropertyContext(hon)
		if err != nil {
			continue
		}
		ap := pstProps{pc: pc, ld: lds, cp: cp}
		if ap.i32(propAttachMethod) == 5 { // 嵌入的邮件
			continue
		}
		data := ap.bin(propAttachData, maxEntryBytes)
		if len(data) == 0 {
			continue
		}
		name := ap.str(propAttachLongName)
		if name == "" {
			name = ap.str(propAttachFilename)
		}
		if name == "" {
			name = ap.str(propDisplayName)
		}
		if name == "" {
			name = "附件"
		}
		out = append(out, &attachment{name: name, data: data})
	}
	return out
}

// pstSkipFolder：路径里不显示的顶层文件夹（「个人文件夹的顶部」「Root - Mailbox」「IPM_SUBTREE」等），
// 邮件显示为「收件箱/主题」。
func pstSkipFolder(depth int, name string) bool {
	return depth == 1 || (depth == 2 && strings.EqualFold(name, "IPM_SUBTREE"))
}

// pstName 把文件夹路径和主题拼成子项的名字；主题里的斜杠换掉（斜杠分隔文件夹）。
func pstName(dir, subject string) string {
	s := strings.TrimSpace(strings.NewReplacer("/", "／", `\`, "＼", "\r", " ", "\n", " ").Replace(subject))
	if s == "" {
		s = "(无主题)"
	}
	if dir == "" {
		return s
	}
	return dir + "/" + s
}

// listPST 逐封列出 Outlook 数据文件里的邮件（各个文件夹，名字是「文件夹/主题」）。
func listPST(p string, opt Options, fn func(*entry) bool) (err error) {
	f, pf, err := pstOpen(p)
	if err != nil {
		return err
	}
	defer f.Close()
	defer pf.Cleanup()
	yield := yieldToOutlook(f)
	defer func() {
		r := recover()
		yield.stop()
		if r != nil {
			err = fmt.Errorf("读取 Outlook 数据文件出错: %v", r)
		}
		if yield.fired.Load() {
			err = ErrMailStoreLocked // 中途让给了 Outlook：读出的不全，按读不了处理
		}
	}()
	seen := map[pst.Identifier]bool{}
	stop := false
	var walk func(id pst.Identifier, dir string, depth int, subs bool)
	walk = func(id pst.Identifier, dir string, depth int, subs bool) {
		for _, mid := range pstMessageIDs(pf, id) {
			if stop || yield.fired.Load() {
				return
			}
			if seen[mid] {
				continue
			}
			seen[mid] = true
			msg, err := pstMessage(pf, mid)
			if err != nil {
				continue
			}
			mi := pstMail(msg)
			size := int64(len(mi.text))
			for _, a := range mi.attachments {
				size += int64(len(a.data))
			}
			e := &entry{name: pstName(dir, mi.subject), size: size, mail: mi}
			if !mi.date.IsZero() {
				e.mtime = mi.date.Unix()
			}
			if fn(e) {
				stop = true
				return
			}
		}
		if !subs || depth >= maxPSTFolder {
			return
		}
		for _, sf := range pstSubfolders(pf, id, 0) {
			if stop || yield.fired.Load() {
				return
			}
			sub := dir
			if !pstSkipFolder(depth+1, sf.name) {
				sub = pstName(dir, sf.name)
			}
			walk(sf.id, sub, depth+1, sf.subs)
		}
	}
	walk(pst.IdentifierRootFolder, "", 0, true)
	return nil
}

// outlookPoll：读 Outlook 数据文件期间多久看一次 Outlook 有没有启动（测试里调短）。
var outlookPoll = time.Second

// outlookYield：Outlook 独占打开它的数据文件，我们开着时它会报「文件正在使用」、启动不了。读的时候 Outlook
// 启动了，就立刻关掉文件让给它（之后作为「Outlook 正在使用」定时再试）。读之前就在运行的不管：它要用的文件
// 已经被它占着，我们打不开；读的是它没在用的文件（如旧的存档）。
type outlookYield struct {
	fired  atomic.Bool
	done   chan struct{}
	exited chan struct{}
}

func yieldToOutlook(f *os.File) *outlookYield {
	y := &outlookYield{done: make(chan struct{}), exited: make(chan struct{})}
	running, poll := outlookRunning, outlookPoll
	if running() {
		close(y.exited)
		return y
	}
	go func() {
		defer close(y.exited)
		t := time.NewTicker(poll)
		defer t.Stop()
		for {
			select {
			case <-y.done:
				return
			case <-t.C:
				if running() {
					y.fired.Store(true)
					f.Close()
					return
				}
			}
		}
	}()
	return y
}

// stop 停止查看，等查看的协程退出（读完以后不再碰文件）。
func (y *outlookYield) stop() {
	close(y.done)
	<-y.exited
}
