package index

import (
	"archive/zip"
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenonestar/zhaozhao/internal/doc"
	"github.com/chenonestar/zhaozhao/internal/volume"
)

// writeDocxWithImage 写一个正文里有一张够大的图的 docx。
func writeDocxWithImage(t *testing.T, p string, seed uint8) {
	t.Helper()
	img := image.NewGray(image.Rect(0, 0, 400, 300))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	for y := 20; y < 280; y += 30 {
		for x := 20; x < 380; x++ {
			img.Set(x, y, color.Gray{seed})
		}
	}
	var pb bytes.Buffer
	png.Encode(&pb, img)
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for name, data := range map[string]string{
		"word/document.xml": `<?xml version="1.0"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>正文里的字</w:t></w:r></w:p></w:body></w:document>`,
		"word/_rels/document.xml.rels": `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/image" Target="media/image1.png"/></Relationships>`,
		"word/media/image1.png": pb.String(),
	} {
		w, _ := zw.Create(name)
		w.Write([]byte(data))
	}
	zw.Close()
	if err := os.WriteFile(p, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// 建索引时认 Office 文件里的图片：普通队列数出有图，文字先进索引，再排到 OCR 队列认图片，记下认过了。
func TestOfficeImageOCRIndexing(t *testing.T) {
	dir := t.TempDir()
	writeDocxWithImage(t, filepath.Join(dir, "扫描件.docx"), 0)
	write(t, filepath.Join(dir, "纯文字.txt"), "没有图片")
	prov := &fakeProv{}
	prov.addKind("v1", "本地", dir, true, volume.KindLocal)
	e := newEnvWith(t, prov, `{"workers":1,"ocrWorkers":1,"legacyWorkers":1,"configVersion":2}`,
		func(m *Manager) { useFakeOCR(t, m, "10ms") })
	if _, err := e.m.AddRoot(dir); err != nil {
		t.Fatal(err)
	}
	e.waitIdle()
	var id int64
	var ocr, check, pages int
	if err := e.m.DB.R.QueryRow(`SELECT id, ocr, img_check, ocr_pages FROM files WHERE name='扫描件.docx'`).Scan(&id, &ocr, &check, &pages); err != nil {
		t.Fatal(err)
	}
	txt, _ := e.m.DB.GetText(id)
	if ocr != 1 || check != 1 || pages != 1 || txt == nil || !strings.Contains(txt.Text, "正文里的字") || !strings.Contains(txt.Text, "fakeocrword") {
		t.Fatalf("ocr=%d img_check=%d pages=%d text=%+v", ocr, check, pages, txt)
	}
	if st := e.m.ImageCheck(); st.Candidates != 0 || st.Files != 0 {
		t.Fatalf("新索引的不用查：%+v", st)
	}
}

// 检查 Office 文件里的图片：没认过图片的 Office 文件逐个数，有图的等确认后才排进 OCR 队列，没有的记下查过了；
// 认过的、OCR 识别过的、不是 Office 文件的不查。
func TestImageCheck(t *testing.T) {
	old := imageCheckRunner
	t.Cleanup(func() { imageCheckRunner = old })
	imageCheckRunner = func(m *Manager, ctx context.Context, path, ext string) doc.Result {
		if strings.HasSuffix(path, "有图.docx") {
			return doc.Result{Status: doc.StatusOK, OCRPages: 3}
		}
		return doc.Result{Status: doc.StatusOK}
	}
	dir := t.TempDir()
	prov := &fakeProv{}
	prov.addKind("v1", "本地", dir, true, volume.KindLocal)
	e := newEnvWith(t, prov, `{"workers":1,"ocrWorkers":1,"legacyWorkers":1,"configVersion":2}`,
		func(m *Manager) { useFakeOCR(t, m, "10ms") })
	e.m.PauseAll()
	r, err := e.m.AddRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	e.waitIdle()
	add := func(name, ext string, state, ocr, check int) {
		if _, err := e.m.DB.W.Exec(`INSERT INTO files(root_id,volume_id,rel_path,inner,name,ext,kind,size,mtime,state,err,hash,text_len,ocr,meta,prio,indexed_at,img_check)
VALUES(?,?,?,'',?,?,'',100,1,?,'','',0,?,'',1,1,?)`, r.ID, r.VolumeID, name, name, ext, state, ocr, check); err != nil {
			t.Fatal(err)
		}
	}
	add("有图.docx", "docx", 1, 0, 0)
	add("没图.xls", "xls", 4, 0, 0)
	add("认过.pptx", "pptx", 1, 0, 1)
	add("识别过.doc", "doc", 1, 1, 0)
	add("排队中.docx", "docx", 0, 0, 0)
	add("文本.txt", "txt", 1, 0, 0)
	if st := e.m.ImageCheck(); st.Candidates != 2 || !st.On {
		t.Fatalf("要查的应是 2 个：%+v", st)
	}
	if err := e.m.StartImageCheck(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "检查完成", 10*time.Second, func() bool { return !e.m.ImageCheck().Running })
	st := e.m.ImageCheck()
	if st.Done != 2 || st.Files != 1 || st.Images != 3 || st.Candidates != 0 {
		t.Fatalf("%+v", st)
	}
	get := func(name string) (s, check int) {
		e.m.DB.R.QueryRow(`SELECT state, img_check FROM files WHERE name=?`, name).Scan(&s, &check)
		return
	}
	if s, c := get("有图.docx"); s != 1 || c != 2 {
		t.Fatalf("有图的等确认，还没排队：state=%d img_check=%d", s, c)
	}
	if _, c := get("没图.xls"); c != 1 {
		t.Fatal("没图的记下查过了")
	}
	if n, err := e.m.QueueImageCheck(); err != nil || n != 1 {
		t.Fatalf("排队：%d %v", n, err)
	}
	var prio int
	e.m.DB.R.QueryRow(`SELECT state, prio FROM files WHERE name='有图.docx'`).Scan(new(int), &prio)
	if s, _ := get("有图.docx"); s != 0 || prio != prioOCR {
		t.Fatalf("确认后排进 OCR 队列：state=%d prio=%d", s, prio)
	}
	if st := e.m.ImageCheck(); st.Files != 0 || st.Queued != 1 {
		t.Fatalf("%+v", st)
	}
	if err := e.m.StartImageCheck(); err == nil {
		t.Fatal("都查过了时应提示没有要查的")
	}
	// 关掉设置时不查
	cfg := e.m.Config()
	cfg.OfficeImageOCR = false
	e.m.SetConfig(cfg)
	if st := e.m.ImageCheck(); st.On || e.m.StartImageCheck() == nil {
		t.Fatalf("关掉时：%+v", st)
	}
}
