package extract

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenonestar/zhaozhao/internal/doc"
	"golang.org/x/text/encoding/simplifiedchinese"
)

// pstFixture 返回 go-pst 模块自带的样本（go mod download 时随模块下载，不放进本仓库）。
func pstFixture(t *testing.T, name string) string {
	t.Helper()
	out, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		t.Skipf("找不到 Go 模块缓存：%v", err)
	}
	p := filepath.Join(strings.TrimSpace(string(out)), "github.com", "mooijtech", "go-pst", "v6@v6.0.2", "data", name)
	if _, err := os.Stat(p); err != nil {
		t.Skipf("没有 go-pst 的样本 %s（先 go mod download）", name)
	}
	return p
}

func childNamed(r doc.Result, inner string) *doc.Child {
	for i := range r.Children {
		if r.Children[i].Inner == inner {
			return &r.Children[i]
		}
	}
	return nil
}

// Outlook 数据文件：每封邮件是一个子项（「文件夹/主题」，带发件人、收件人、时间），附件是邮件下面的子项。
func TestPST(t *testing.T) {
	p := pstFixture(t, "support.pst")
	r := Extract(p, "pst", DefaultOptions())
	if r.Status != doc.StatusOK || r.Err != "" {
		t.Fatalf("%s %s", r.Status, r.Err)
	}
	mails, atts := 0, 0
	for _, c := range r.Children {
		if c.Meta != "" {
			mails++
		} else {
			atts++
		}
	}
	if mails != 17 || atts != 2 {
		t.Fatalf("邮件 %d 封、附件 %d 个", mails, atts)
	}
	m := childNamed(r, "Drafts/Release 9.5.2")
	if m == nil || !strings.Contains(m.Meta, `support@hackingteam.com`) || !strings.Contains(m.Meta, `"date":"2015-02-02`) ||
		!strings.HasPrefix(m.Text, "Release 9.5.2\n") || !strings.Contains(m.Text, "we release version 9.5.2") {
		t.Fatalf("邮件：%+v", m)
	}
	a := childNamed(r, "Sent Messages/IMPORTANT: Support portal downtime for maintenance › support@hackingteam.it.asc")
	if a == nil || !strings.Contains(a.Text, "BEGIN PGP PUBLIC KEY BLOCK") {
		t.Fatalf("附件：%+v", a)
	}

	// 打开邮件：拼成 .eml（原文件里没有邮件原文），附件照原样
	dir := t.TempDir()
	out, err := ExtractInner(p, "Sent Messages/IMPORTANT: Support portal downtime for maintenance", dir, DefaultOptions())
	if err != nil || !strings.HasSuffix(out, ".eml") {
		t.Fatalf("打开邮件：%q %v", out, err)
	}
	raw, _ := os.ReadFile(out)
	mi, err := parseEML(raw, DefaultOptions())
	if err != nil || mi.subject != "IMPORTANT: Support portal downtime for maintenance" || len(mi.attachments) != 2 {
		t.Fatalf("拼出的邮件：%v %+v", err, mi)
	}
	out, err = ExtractInner(p, "Sent Messages/IMPORTANT: Support portal downtime for maintenance › support@hackingteam.it.asc", dir, DefaultOptions())
	if b, _ := os.ReadFile(out); err != nil || !strings.Contains(string(b), "BEGIN PGP PUBLIC KEY BLOCK") {
		t.Fatalf("打开附件：%q %v", out, err)
	}

	// 32 位（ANSI 之外的老格式）样本：主题开头的前缀标记去掉
	r = Extract(pstFixture(t, "32-bit.pst"), "pst", DefaultOptions())
	if len(r.Children) != 1 || r.Children[0].Inner != "Calendar/Updated: Olympus training for new hires" {
		t.Fatalf("32-bit.pst：%+v", r.Children)
	}

	// 不是 Outlook 数据文件
	bad := filepath.Join(t.TempDir(), "坏.pst")
	os.WriteFile(bad, []byte("not a pst file at all, just some text"), 0o600)
	if r := Extract(bad, "pst", DefaultOptions()); r.Status != doc.StatusFailed || !strings.Contains(r.Err, "Outlook") {
		t.Fatalf("坏文件：%+v", r)
	}
	if err := os.Remove(bad); err != nil { // 读不了的文件也要关掉（Windows 上开着的文件删不掉）
		t.Fatal(err)
	}
}

// 大一些的样本（Enron 公开邮件，29 MB）：邮件、附件（doc、xls、pps）都读出来。
func TestPSTEnron(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	r := Extract(pstFixture(t, "enron.pst"), "pst", DefaultOptions())
	mails, docs := 0, 0
	for _, c := range r.Children {
		switch {
		case c.Meta != "":
			mails++
		case strings.HasSuffix(c.Inner, ".doc") && c.Status == doc.StatusOK:
			docs++
		}
	}
	if r.Status != doc.StatusOK || mails != 2178 || docs < 50 {
		t.Fatalf("%s %q 邮件 %d 封，doc 附件 %d 个", r.Status, r.Err, mails, docs)
	}
}

// ANSI 格式（Outlook 2002 及以前）的字符串按代码页解，不知道代码页时自动判断。
func TestDecodeCodepage(t *testing.T) {
	gbk, _ := simplifiedchinese.GBK.NewEncoder().Bytes([]byte("采购合同"))
	for _, cp := range []int{936, 0} {
		if s := decodeCodepage(gbk, cp); s != "采购合同" {
			t.Errorf("cp %d：%q", cp, s)
		}
	}
	if s := decodeCodepage([]byte("合同 ok"), 0); s != "合同 ok" {
		t.Errorf("UTF-8：%q", s)
	}
	if s := pstSubject("\x01\x04RE: 合同"); s != "RE: 合同" {
		t.Errorf("前缀标记：%q", s)
	}
	if n := pstName("收件箱", "关于 A/B 的报价"); n != "收件箱/关于 A／B 的报价" {
		t.Errorf("名字：%q", n)
	}
}

// 读的时候 Outlook 启动了：马上松开文件（不然 Outlook 打不开它），算作「Outlook 正在使用」；之前就开着的不管。
func TestPSTYieldToOutlook(t *testing.T) {
	p := pstFixture(t, "support.pst")
	defer func(f func() bool, d time.Duration) { outlookRunning, outlookPoll = f, d }(outlookRunning, outlookPoll)
	outlookPoll = time.Millisecond
	calls := 0
	outlookRunning = func() bool { calls++; return calls > 1 }
	opt := DefaultOptions()
	opt.SetProgress(func(string) { time.Sleep(5 * time.Millisecond) }) // 每封邮件慢一点，保证读完之前看到 Outlook 启动
	if r := Extract(p, "pst", opt); r.Status != doc.StatusFailed || r.Err != ErrMailStoreLocked.Error() || len(r.Children) != 0 {
		t.Fatalf("%s %q 子项 %d 个", r.Status, r.Err, len(r.Children))
	}
	outlookRunning = func() bool { return true }
	if r := Extract(p, "pst", DefaultOptions()); r.Status != doc.StatusOK || len(r.Children) != 19 {
		t.Fatalf("之前就开着：%s %q", r.Status, r.Err)
	}
}
