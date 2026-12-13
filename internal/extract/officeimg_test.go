package extract

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/chenonestar/zhaozhao/internal/doc"
	"golang.org/x/image/bmp"
)

func testPicture(w, h int, seed uint8) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := uint8(255)
			if (y/10)%3 == 0 {
				c = seed
			}
			img.Set(x, y, color.RGBA{c, c, c, 255})
		}
	}
	return img
}

func pngBytes(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func jpegBytes(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// writeZip 按给定的部件写一个 zip（docx/xlsx/pptx/odt）。
func officeZip(t *testing.T, name string, parts map[string][]byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for n, b := range parts {
		w, _ := zw.Create(n)
		w.Write(b)
	}
	zw.Close()
	f.Close()
	return p
}

func rels(items ...string) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`)
	for i := 0; i+1 < len(items); i += 2 {
		b.WriteString(`<Relationship Id="rId` + string(rune('1'+i/2)) + `" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/` +
			items[i] + `" Target="` + items[i+1] + `"/>`)
	}
	b.WriteString(`</Relationships>`)
	return []byte(b.String())
}

func resetImageCache() {
	imgTextCache.Lock()
	imgTextCache.m = nil
	imgTextCache.Unlock()
}

func fakeOCROptions() Options {
	opt := DefaultOptions()
	opt.OfficeImages = true
	opt.OCR = OCRConfig{Command: os.Args[0], Args: []string{"-test.run=^$"}, MinSide: 50, PageSec: 30}
	return opt
}

// Word 正文、PPT 各张幻灯片、Excel 各个工作表、ODF 的图片：够大的才认，页眉里的、小图标不认，同一张图只认一次；
// 认出的字接在文字后面并标上位置；没有 OCR 组件时只数有几张（NeedOCR）。
func TestOfficeImagesOOXML(t *testing.T) {
	t.Setenv("ZZ_FAKE_OCR", "1")
	defer ShutdownOCR()
	resetImageCache()
	big1 := pngBytes(t, testPicture(400, 300, 0))
	big2 := jpegBytes(t, testPicture(500, 260, 60))
	icon := pngBytes(t, testPicture(40, 40, 0))
	logo := pngBytes(t, testPicture(600, 200, 30))
	docBody := `<?xml version="1.0"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>正文文字</w:t></w:r></w:p></w:body></w:document>`
	docx := officeZip(t, "图片.docx", map[string][]byte{
		"word/document.xml":            []byte(docBody),
		"word/_rels/document.xml.rels": rels("image", "media/image1.png", "image", "media/image2.jpeg", "image", "media/image3.png", "image", "media/image1.png", "header", "header1.xml"),
		"word/header1.xml":             []byte(`<?xml version="1.0"?><w:hdr xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"/>`),
		"word/_rels/header1.xml.rels":  rels("image", "media/logo.png"),
		"word/media/image1.png":        big1,
		"word/media/image2.jpeg":       big2,
		"word/media/image3.png":        icon,
		"word/media/logo.png":          logo,
	})

	// 没有 OCR 组件：只数
	opt := DefaultOptions()
	opt.OfficeImages = true
	r := Extract(docx, "docx", opt)
	if r.Status != doc.StatusOK || !r.NeedOCR || r.OCRPages != 2 || !strings.Contains(r.Text, "正文文字") {
		t.Fatalf("只数图片: %+v", r)
	}
	// 关掉时不管图片
	opt.OfficeImages = false
	if r := Extract(docx, "docx", opt); r.NeedOCR || r.OCRPages != 0 {
		t.Fatalf("关掉时: %+v", r)
	}
	// 只数（检查 0.2.20 及以前索引的文件）
	if r := Extract(docx, "docx", Options{ImageCheck: true}); r.OCRPages != 2 || r.Text != "" {
		t.Fatalf("ImageCheck: %+v", r)
	}

	// 有 OCR 组件：认出来接在后面
	opt = fakeOCROptions()
	var prog []string
	opt.SetProgress(func(s string) { prog = append(prog, s) })
	r = Extract(docx, "docx", opt)
	if r.Status != doc.StatusOK || !r.OCR || r.NeedOCR || r.OCRPages != 2 {
		t.Fatalf("%+v", r)
	}
	if !strings.HasPrefix(r.Text, "正文文字") || !strings.Contains(r.Text, "fakepage-img1") || !strings.Contains(r.Text, "fakepage-img2") ||
		strings.Contains(r.Text, "fakepage-img3") {
		t.Fatalf("文字: %q", r.Text)
	}
	rs := []rune(r.Text)
	var labels []string
	for _, l := range r.Locs {
		if !strings.HasPrefix(l.Label, "图片") {
			continue // 段落位置
		}
		labels = append(labels, l.Label)
		if l.Label == "图片 2" && !strings.HasPrefix(string(rs[l.Off:]), "fakepage-img2") {
			t.Fatalf("位置不对: %+v %q", l, string(rs[l.Off:]))
		}
	}
	if strings.Join(labels, ",") != "图片 1,图片 2" {
		t.Fatalf("位置: %v", r.Locs)
	}
	if len(prog) != 2 || prog[1] != "图片 2/2" {
		t.Fatalf("进度: %v", prog)
	}

	// 只有图片的文档：认出字后不再是「没有文字内容」
	resetImageCache()
	only := officeZip(t, "只有图.docx", map[string][]byte{
		"word/document.xml":            []byte(`<?xml version="1.0"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body/></w:document>`),
		"word/_rels/document.xml.rels": rels("image", "media/a.png"),
		"word/media/a.png":             big1,
	})
	if r := Extract(only, "docx", opt); r.Status != doc.StatusOK || strings.TrimSpace(r.Text) != "fakepage-img1" || r.Locs[0].Off != 0 {
		t.Fatalf("只有图: %+v", r)
	}

	// PPT：每张幻灯片的图片，母版里的不认
	resetImageCache()
	slide := `<?xml version="1.0"?><p:sld xmlns:p="http://schemas.openxmlformats.org/presentationml/2006/main" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main"><p:cSld><p:spTree><p:sp><p:txBody><a:p><a:r><a:t>幻灯片文字</a:t></a:r></a:p></p:txBody></p:sp></p:spTree></p:cSld></p:sld>`
	pptx := officeZip(t, "图片.pptx", map[string][]byte{
		"ppt/slides/slide1.xml":                        []byte(slide),
		"ppt/slides/slide2.xml":                        []byte(slide),
		"ppt/slides/_rels/slide1.xml.rels":             rels("image", "../media/image1.png", "slideLayout", "../slideLayouts/slideLayout1.xml"),
		"ppt/slides/_rels/slide2.xml.rels":             rels("image", "../media/image2.jpeg"),
		"ppt/slideMasters/_rels/slideMaster1.xml.rels": rels("image", "../media/logo.png"),
		"ppt/media/image1.png":                         big1,
		"ppt/media/image2.jpeg":                        big2,
		"ppt/media/logo.png":                           logo,
	})
	r = Extract(pptx, "pptx", opt)
	if r.Status != doc.StatusOK || r.OCRPages != 2 || !strings.Contains(r.Text, "fakepage-img2") {
		t.Fatalf("pptx: %+v", r)
	}
	if n := len(r.Locs); n < 2 || r.Locs[n-1].Label != "幻灯片 2 图片" || r.Locs[n-2].Label != "幻灯片 1 图片" {
		t.Fatalf("pptx 位置: %+v", r.Locs)
	}

	// Excel：工作表 → 绘图 → 图片
	resetImageCache()
	xlsx := officeZip(t, "图片.xlsx", map[string][]byte{
		"xl/workbook.xml":                     []byte(`<?xml version="1.0"?><workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="扫描件" sheetId="1" r:id="rId1"/><sheet name="空表" sheetId="2" r:id="rId2"/></sheets></workbook>`),
		"xl/_rels/workbook.xml.rels":          rels("worksheet", "worksheets/sheet1.xml", "worksheet", "worksheets/sheet2.xml"),
		"xl/worksheets/sheet1.xml":            []byte(`<?xml version="1.0"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData><row r="1"><c r="A1" t="inlineStr"><is><t>表格文字</t></is></c></row></sheetData></worksheet>`),
		"xl/worksheets/sheet2.xml":            []byte(`<?xml version="1.0"?><worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData/></worksheet>`),
		"xl/worksheets/_rels/sheet1.xml.rels": rels("drawing", "../drawings/drawing1.xml"),
		"xl/drawings/_rels/drawing1.xml.rels": rels("image", "../media/image1.png", "image", "../media/image2.png"),
		"xl/drawings/drawing1.xml":            []byte(`<xdr:wsDr xmlns:xdr="x"/>`),
		"xl/media/image1.png":                 big1,
		"xl/media/image2.png":                 icon,
	})
	r = Extract(xlsx, "xlsx", opt)
	if r.Status != doc.StatusOK || r.OCRPages != 1 || !strings.Contains(r.Text, "表格文字") || !strings.Contains(r.Text, "fakepage-img1") ||
		r.Locs[len(r.Locs)-1].Label != "扫描件 图片" {
		t.Fatalf("xlsx: %+v", r)
	}

	// ODF：Pictures 里的图片
	resetImageCache()
	odt := officeZip(t, "图片.odt", map[string][]byte{
		"mimetype":       []byte("application/vnd.oasis.opendocument.text"),
		"content.xml":    []byte(`<?xml version="1.0"?><office:document-content xmlns:office="urn:oasis:names:tc:opendocument:xmlns:office:1.0" xmlns:text="urn:oasis:names:tc:opendocument:xmlns:text:1.0"><office:body><office:text><text:p>文档文字</text:p></office:text></office:body></office:document-content>`),
		"Pictures/1.png": big1,
		"Pictures/2.png": icon,
	})
	r = Extract(odt, "odt", opt)
	if r.Status != doc.StatusOK || r.OCRPages != 1 || !strings.Contains(r.Text, "文档文字") || !strings.Contains(r.Text, "fakepage-img1") {
		t.Fatalf("odt: %+v", r)
	}
}

// blip 拼一条 OfficeArt BLIP 记录。
func blip(recType, inst uint16, uids int, data []byte) []byte {
	hdr := 16*uids + 1
	b := make([]byte, 8+hdr, 8+hdr+len(data))
	binary.LittleEndian.PutUint16(b, inst<<4)
	binary.LittleEndian.PutUint16(b[2:], recType)
	binary.LittleEndian.PutUint32(b[4:], uint32(hdr+len(data)))
	return append(b, data...)
}

// 老格式里的图片：按 BLIP 记录头取出 PNG、JPEG、DIB（补上 BMP 文件头）；Excel 的绘图组拆在多个记录里时拼起来。
func TestScanBlips(t *testing.T) {
	big := testPicture(400, 300, 0)
	pngB := pngBytes(t, big)
	jpgB := jpegBytes(t, testPicture(320, 240, 90))
	var bm bytes.Buffer
	bmp.Encode(&bm, testPicture(300, 220, 30))
	dib := bm.Bytes()[14:]

	var s []byte
	s = append(s, []byte("前面的杂数据\xF0\x1E\x00\xF0")...)
	s = append(s, blip(0xF01E, 0x6E0, 1, pngB)...)
	s = append(s, 0, 1, 2, 3)
	s = append(s, blip(0xF01D, 0x46B, 2, jpgB)...)
	s = append(s, blip(0xF01F, 0x7A8, 1, dib)...)
	s = append(s, blip(0xF01A, 0x3D4, 1, []byte("EMF 矢量图，不认"))...)
	s = append(s, blip(0xF01E, 0x6E0, 1, pngB)...) // 重复的
	var got []string
	scanBlips(s, func(data []byte, ext string) bool {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s 解不开: %v", ext, err)
		}
		got = append(got, ext+":"+strconv.Itoa(cfg.Width))
		return true
	})
	if strings.Join(got, ",") != ".png:400,.jpg:320,.bmp:300,.png:400" {
		t.Fatalf("%v", got)
	}

	// Excel：绘图组记录（0x00EB）后面跟续记录（0x003C），图片数据跨记录
	group := blip(0xF01E, 0x6E0, 1, pngB)
	var wb []byte
	rec := func(typ uint16, b []byte) {
		h := make([]byte, 4)
		binary.LittleEndian.PutUint16(h, typ)
		binary.LittleEndian.PutUint16(h[2:], uint16(len(b)))
		wb = append(append(wb, h...), b...)
	}
	rec(0x0809, []byte{0, 6, 5, 0})
	for i := 0; i < len(group); i += 8224 {
		typ := uint16(0x003C)
		if i == 0 {
			typ = 0x00EB
		}
		rec(typ, group[i:min(i+8224, len(group))])
	}
	rec(0x000A, nil)
	if !bytes.Equal(xlsDrawingGroup(wb), group) {
		t.Fatal("绘图组没拼对")
	}
}

// LibreOffice 存的 doc/xls/ppt（tools/make_image_fixtures.py）：两张够大的图，小图标和重复的图不认。
func TestOfficeImagesLegacy(t *testing.T) {
	t.Setenv("ZZ_FAKE_OCR", "1")
	defer ShutdownOCR()
	for _, c := range []struct{ name, as string }{
		{"图片.doc", "图片.doc"}, {"图片.doc", "图片.wps"}, {"图片.xls", "图片.xls"}, {"图片.xls", "图片.et"},
		{"图片.ppt", "图片.ppt"}, {"图片.ppt", "图片.dps"},
	} {
		p := copyAs(t, c.name, c.as)
		ext := Ext(c.as)
		if r := Extract(p, ext, Options{ImageCheck: true}); r.OCRPages != 2 {
			t.Errorf("%s ImageCheck: %+v", c.as, r)
		}
		resetImageCache()
		opt := fakeOCROptions()
		opt.LegacyMode = LegacyNative
		r := Extract(p, ext, opt)
		if r.Status != doc.StatusOK || r.OCRPages != 2 || !strings.Contains(r.Text, "fakepage-img1") || !strings.Contains(r.Text, "fakepage-img2") {
			t.Errorf("%s: %+v", c.as, r)
		}
	}
}
