package openat

import (
	"strings"
	"testing"
)

func TestLocParsing(t *testing.T) {
	if (Hit{Loc: "第12页"}).Page() != 12 || (Hit{Loc: "第3页图片 2"}).Page() != 3 || (Hit{Loc: "Sheet1!B2"}).Page() != 0 {
		t.Fatal("页码")
	}
	if (Hit{Loc: "幻灯片 5 备注"}).Slide() != 5 || (Hit{Loc: "幻灯片 12"}).Slide() != 12 {
		t.Fatal("幻灯片")
	}
	for loc, want := range map[string][2]string{
		"Sheet1!B2":      {"Sheet1", "B2"},
		"报销!AA103（批注）":   {"报销", "AA103"},
		"第二页（批注或文本框）":    {"第二页", ""},
		"a!b!C7":         {"a!b", "C7"},
		"第3页":            {"", ""},
		"Sheet1!notcell": {"", ""},
	} {
		s, c := Hit{Loc: loc}.Cell()
		if s != want[0] || c != want[1] {
			t.Errorf("%s → %q %q", loc, s, c)
		}
	}
}

func TestDecide(t *testing.T) {
	const pdf = `D:\资料\合同 2025.pdf`
	h := Hit{Text: "违约金", Loc: "第3页", Nth: 1, Line: 40}
	cases := []struct {
		path, ext, app string
		text           bool
		hit            Hit
		how            How
		want           string // Args 连起来或脚本的 ProgID
	}{
		{pdf, "pdf", `C:\Program Files\Adobe\Acrobat DC\Acrobat\Acrobat.exe`, false, h, Run, "/A page=3 " + pdf},
		{pdf, "PDF", `C:\Program Files (x86)\Adobe\Acrobat Reader DC\Reader\AcroRd32.exe`, false, h, Run, "/A page=3 " + pdf},
		{pdf, "pdf", `C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`, false, h, Run, "file:///D:/%E8%B5%84%E6%96%99/%E5%90%88%E5%90%8C%202025.pdf#page=3"},
		{pdf, "pdf", `C:\SumatraPDF\SumatraPDF.exe`, false, h, Run, "-page 3 " + pdf},
		{pdf, "pdf", `C:\WPS Office\12.1\office6\wpspdf.exe`, false, h, Plain, ""}, // 不知道怎么跳页
		{pdf, "pdf", "", false, h, Plain, ""},
		{pdf, "pdf", `C:\x\Acrobat.exe`, false, Hit{Text: "a"}, Plain, ""}, // 没有页码（文字层的 PDF 都有页码，这里防御）
		{`D:\a.docx`, "docx", `C:\Program Files\Microsoft Office\root\Office16\WINWORD.EXE`, false, h, Script, "Word.Application"},
		{`D:\a.doc`, "doc", `C:\Users\u\AppData\Local\Kingsoft\WPS Office\ksolaunch.exe`, false, h, Script, "KWps.Application"},
		{`D:\a.docx`, "docx", `C:\Program Files\LibreOffice\program\soffice.exe`, false, h, Plain, ""},
		{`D:\a.xlsx`, "xlsx", `C:\Office16\EXCEL.EXE`, false, Hit{Text: "x", Loc: "报销!B2"}, Script, "Excel.Application"},
		{`D:\a.et`, "et", `C:\WPS Office\office6\et.exe`, false, Hit{Text: "x"}, Script, "KET.Application"},
		{`D:\a.xlsx`, "xlsx", `C:\Office16\EXCEL.EXE`, false, Hit{}, Plain, ""},
		{`D:\a.pptx`, "pptx", `C:\Office16\POWERPNT.EXE`, false, Hit{Text: "x", Loc: "幻灯片 4"}, Script, "PowerPoint.Application"},
		{`D:\a.pptx`, "pptx", `C:\Office16\POWERPNT.EXE`, false, Hit{Text: "x"}, Plain, ""},
		{`D:\a.txt`, "txt", `C:\Notepad++\notepad++.exe`, true, h, Run, `-n40 D:\a.txt`},
		{`D:\a.go`, "go", `C:\Users\u\AppData\Local\Programs\Microsoft VS Code\Code.exe`, true, h, Run, `-g D:\a.go:40`},
		{`D:\a.txt`, "txt", `C:\Windows\system32\NOTEPAD.EXE`, true, h, Plain, ""},
		{`D:\a.csv`, "csv", `C:\Notepad++\notepad++.exe`, true, h, Run, `-n40 D:\a.csv`},
		{`D:\a.csv`, "csv", `C:\Office16\EXCEL.EXE`, true, h, Script, "Excel.Application"},
		// 图片上认出的字：Word、Excel 里查找不到，普通打开；PPT 还能跳到那张幻灯片
		{`D:\a.docx`, "docx", `C:\Office16\WINWORD.EXE`, false, Hit{Text: "x", Loc: "图片 2"}, Plain, ""},
		{`D:\a.xlsx`, "xlsx", `C:\Office16\EXCEL.EXE`, false, Hit{Text: "x", Loc: "Sheet1 图片"}, Plain, ""},
		{`D:\a.pptx`, "pptx", `C:\Office16\POWERPNT.EXE`, false, Hit{Text: "x", Loc: "幻灯片 5 图片"}, Script, "PowerPoint.Application"},
		{`D:\a.xlsx`, "xlsx", `C:\Office16\EXCEL.EXE`, false, Hit{Text: "x", Loc: "图片!B2"}, Script, "Excel.Application"},
	}
	for _, c := range cases {
		p := Decide(c.path, c.ext, c.app, c.text, c.hit)
		got := ""
		switch p.How {
		case Run:
			got = strings.Join(p.Args, " ")
		case Script:
			got = p.Env["ZZ_PROGID"]
		}
		if p.How != c.how || got != c.want {
			t.Errorf("%s / %s: how=%d %q，想要 how=%d %q", c.path, c.app, p.How, got, c.how, c.want)
		}
		if p.How != Plain && (p.App == "" || p.Note == "") {
			t.Errorf("%s / %s: 没有程序名或说明 %+v", c.path, c.app, p)
		}
	}
	// 参数放在环境变量里传给脚本
	p := Decide(`D:\a b\合同.docx`, "docx", `C:\x\WINWORD.EXE`, false, h)
	if p.Env["ZZ_FILE"] != `D:\a b\合同.docx` || p.Env["ZZ_TEXT"] != "违约金" || p.Env["ZZ_NTH"] != "1" || !strings.Contains(p.Script, "$env:ZZ_FILE") {
		t.Fatalf("%+v", p.Env)
	}
	x := Decide(`D:\a.xlsx`, "xlsx", `C:\x\EXCEL.EXE`, false, Hit{Text: "t", Loc: "报销!AB12（批注）"})
	if x.Env["ZZ_SHEET"] != "报销" || x.Env["ZZ_CELL"] != "AB12" || x.Note != "选中 报销!AB12" {
		t.Fatalf("%+v", x)
	}
	for _, s := range []string{wordScript, excelScript, pptScript} {
		if !strings.Contains(s, "'opened'") || !strings.Contains(s, "'found'") || !strings.Contains(s, "GetActiveObject") {
			t.Fatal("脚本应输出 opened/found，并先用已经开着的程序")
		}
	}
}

func TestFileURL(t *testing.T) {
	for in, want := range map[string]string{
		`C:\a b\c.pdf`:          "file:///C:/a%20b/c.pdf",
		`\\server\share\文件.pdf`: "file://server/share/%E6%96%87%E4%BB%B6.pdf",
		`D:\100%.pdf`:           "file:///D:/100%25.pdf",
	} {
		if got := FileURL(in); got != want {
			t.Errorf("%s → %s，想要 %s", in, got, want)
		}
	}
}
