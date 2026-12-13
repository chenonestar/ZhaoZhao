package extract

import (
	"archive/zip"
	"bytes"
	"crypto/sha1"
	"encoding/binary"
	"errors"
	"image"
	"io"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/chenonestar/zhaozhao/internal/doc"
	"github.com/chenonestar/zhaozhao/internal/logx"
	"golang.org/x/image/tiff"
)

// Office 文件里的图片 OCR：Word 里贴的扫描件、截图，PPT 里的图片，Excel 里的图片。
//
// - 新格式（docx/xlsx/pptx）：按关系文件找正文（Word）、各张幻灯片（PPT）、各个工作表（Excel）引用的图片，
//   页眉页脚、母版、版式里的图片（多是标志、背景）不算；ODF（odt/ods/odp）取 Pictures 里的图片。
// - 老格式（doc/xls/ppt 和 WPS 的 wps/et/dps）：图片以 OfficeArt BLIP 记录存放（Word 在 Data、WordDocument
//   等流里，PPT 在 Pictures 流里，Excel 在工作簿流的绘图组记录里），按记录头取出 JPEG、PNG、DIB（位图）、TIFF。
// - 矢量图（EMF、WMF）不认；太小的图（图标、分隔线、小标志）不认；同一个文件里重复的图只认一次。
//
// 普通队列只数有几张值得认的图（结果的 NeedOCR、OCRPages），文字先进索引；有图的文件再排到 OCR 队列识别，
// 认出的字接在后面，位置标记为「图片 3」「幻灯片 5 图片」「Sheet1 图片」。

const (
	maxOfficeImages = 200       // 一个文件最多认多少张图
	minImageArea    = 60000     // 宽 × 高至少这么多像素（约 300×200）
	minImageSide    = 50        // 宽、高都至少这么多像素
	maxImageBytes   = 100 << 20 // 单张图最多读这么大
	maxOLEBytes     = 512 << 20 // 老格式文件超过这么大不找图（整个流要读进内存）
)

// imageWorth 判断这么大的图值不值得认。
func imageWorth(w, h int) bool { return w*h >= minImageArea && min(w, h) >= minImageSide }

// officeImage 是 Office 文件里的一张图。
type officeImage struct {
	label string
	data  []byte // 只数图时为空
	ext   string // ".jpg"、".png"、".bmp"、".gif"、".tif"
}

// hasOfficeImages 说明这种格式要不要找图片。
func hasOfficeImages(h handler, ext string) bool {
	switch h {
	case hDocx, hXlsx, hPptx, hODF:
		return true
	case hLegacy:
		return ext != "rtf"
	}
	return false
}

var rasterExt = map[string]string{"png": ".png", "jpg": ".jpg", "jpeg": ".jpg", "jpe": ".jpg", "bmp": ".bmp", "gif": ".gif",
	"tif": ".tif", "tiff": ".tif", "webp": ".webp"}

// officeImages 找出文件里值得认的图片。load 为假时只看尺寸、不读图片数据（普通队列只数有几张）。
func officeImages(p string, h handler, ext string, load bool) ([]officeImage, error) {
	switch h {
	case hDocx, hXlsx, hPptx:
		if isOLE(p) {
			return nil, nil // 加密的
		}
		return ooxmlImages(p, h, load)
	case hODF:
		return odfImages(p, load)
	case hLegacy:
		return oleImages(p, ext, load)
	}
	return nil, nil
}

// zipImage 读 zip 里的一张图：看尺寸，值得认时（load 时）读出数据。
func zipImage(f *zip.File, label string, load bool) (officeImage, bool) {
	e, ok := rasterExt[strings.TrimPrefix(strings.ToLower(path.Ext(f.Name)), ".")]
	if !ok || f.UncompressedSize64 > maxImageBytes {
		return officeImage{}, false
	}
	rc, err := f.Open()
	if err != nil {
		return officeImage{}, false
	}
	defer rc.Close()
	var buf bytes.Buffer
	cfg, _, err := image.DecodeConfig(io.TeeReader(rc, &buf))
	if err != nil || !imageWorth(cfg.Width, cfg.Height) {
		return officeImage{}, false
	}
	img := officeImage{label: label, ext: e}
	if load {
		rest, err := io.ReadAll(io.LimitReader(rc, maxImageBytes))
		if err != nil {
			return officeImage{}, false
		}
		img.data = append(buf.Bytes(), rest...)
	}
	return img, true
}

// imageTargets 返回 part 的关系文件里引用的图片部件（按关系文件里的顺序）。
func imageTargets(zr *zip.ReadCloser, part string) []string {
	r := readRels(zr, part)
	if r == nil {
		return nil
	}
	var out []string
	for _, rel := range r.Rels {
		if strings.HasSuffix(rel.Type, "/image") && rel.Mode != "External" {
			out = append(out, resolveTarget(part, rel.Target))
		}
	}
	return out
}

func ooxmlImages(p string, h handler, load bool) ([]officeImage, error) {
	zr, err := openZip(p)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	var out []officeImage
	seen := map[string]bool{}
	add := func(target, label string) {
		if seen[target] || len(out) >= maxOfficeImages {
			return
		}
		seen[target] = true
		if f := findPart(zr, target); f != nil {
			if img, ok := zipImage(f, label, load); ok {
				out = append(out, img)
			}
		}
	}
	switch h {
	case hDocx:
		n := 0
		for _, t := range imageTargets(zr, "word/document.xml") {
			if !seen[t] {
				n++
				add(t, "图片 "+strconv.Itoa(n))
			}
		}
	case hPptx:
		for i, s := range partsMatching(zr, slideRe) {
			for _, t := range imageTargets(zr, s.Name) {
				add(t, "幻灯片 "+strconv.Itoa(i+1)+" 图片")
			}
		}
	case hXlsx:
		for _, s := range xlsxSheets(zr) {
			r := readRels(zr, s.part)
			if r == nil {
				continue
			}
			for _, rel := range r.Rels {
				if strings.HasSuffix(rel.Type, "/drawing") && rel.Mode != "External" {
					for _, t := range imageTargets(zr, resolveTarget(s.part, rel.Target)) {
						add(t, s.name+" 图片")
					}
				}
			}
		}
	}
	return out, nil
}

func odfImages(p string, load bool) ([]officeImage, error) {
	zr, err := openZip(p)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	var out []officeImage
	n := 0
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, "Pictures/") || len(out) >= maxOfficeImages {
			continue
		}
		n++
		if img, ok := zipImage(f, "图片 "+strconv.Itoa(n), load); ok {
			out = append(out, img)
		}
	}
	return out, nil
}

// ---- 老格式：OfficeArt BLIP 记录 ----

// blipKind 返回 BLIP 记录类型对应的图片格式和记录实例号对应的 UID 个数（1 或 2）；不是位图 BLIP 时 ok 为假。
func blipKind(recType, inst uint16) (ext string, uids int, ok bool) {
	var a, b uint16
	switch recType {
	case 0xF01D: // JPEG（RGB）
		ext, a, b = ".jpg", 0x46A, 0x46B
	case 0xF02A: // JPEG（CMYK）
		ext, a, b = ".jpg", 0x6E2, 0x6E3
	case 0xF01E: // PNG
		ext, a, b = ".png", 0x6E0, 0x6E1
	case 0xF01F: // DIB
		ext, a, b = ".bmp", 0x7A8, 0x7A9
	case 0xF029: // TIFF
		ext, a, b = ".tif", 0x6E4, 0x6E5
	default:
		return "", 0, false
	}
	switch inst {
	case a:
		return ext, 1, true
	case b:
		return ext, 2, true
	}
	return "", 0, false
}

// scanBlips 在数据里找 BLIP 记录，逐个交给 emit（数据是图片本身：JPEG、PNG、TIFF 原样，DIB 补上 BMP 文件头）。
func scanBlips(b []byte, emit func(data []byte, ext string) bool) {
	for i := 0; i+8 <= len(b); i++ {
		if b[i+3] != 0xF0 {
			continue
		}
		vi := binary.LittleEndian.Uint16(b[i:])
		if vi&0xF != 0 {
			continue
		}
		ext, uids, ok := blipKind(binary.LittleEndian.Uint16(b[i+2:]), vi>>4)
		if !ok {
			continue
		}
		n := int(binary.LittleEndian.Uint32(b[i+4:]))
		hdr := 16*uids + 1
		if n < hdr+16 || n > len(b)-i-8 {
			continue
		}
		data := b[i+8+hdr : i+8+n]
		if ext == ".bmp" {
			if data = dibToBMP(data); data == nil {
				continue
			}
		}
		if !emit(data, ext) {
			return
		}
		i += 8 + n - 1
	}
}

// dibToBMP 给 DIB（BITMAPINFOHEADER + 调色板 + 像素）补上 14 字节的 BMP 文件头。
func dibToBMP(d []byte) []byte {
	if len(d) < 40 {
		return nil
	}
	size := int(binary.LittleEndian.Uint32(d))
	if size < 12 || size > len(d) {
		return nil
	}
	off := 14 + size
	if size >= 40 {
		bits := int(binary.LittleEndian.Uint16(d[14:]))
		comp := binary.LittleEndian.Uint32(d[16:])
		colors := int(binary.LittleEndian.Uint32(d[32:]))
		if colors == 0 && bits <= 8 {
			colors = 1 << bits
		}
		off += colors * 4
		if comp == 3 && size == 40 {
			off += 12
		}
	}
	out := make([]byte, 14+len(d))
	out[0], out[1] = 'B', 'M'
	binary.LittleEndian.PutUint32(out[2:], uint32(len(out)))
	binary.LittleEndian.PutUint32(out[10:], uint32(off))
	copy(out[14:], d)
	return out
}

// xlsDrawingGroup 把 Excel 工作簿流里的绘图组记录（MsoDrawingGroup，0x00EB）连同后面的续记录（Continue，
// 0x003C）拼起来：图片数据被拆在多个记录里。
func xlsDrawingGroup(wb []byte) []byte {
	var out []byte
	in := false
	for i := 0; i+4 <= len(wb); {
		typ := binary.LittleEndian.Uint16(wb[i:])
		n := int(binary.LittleEndian.Uint16(wb[i+2:]))
		if i+4+n > len(wb) {
			break
		}
		switch {
		case typ == 0x00EB:
			out, in = append(out, wb[i+4:i+4+n]...), true
		case typ == 0x003C && in:
			out = append(out, wb[i+4:i+4+n]...)
		default:
			in = false
		}
		i += 4 + n
	}
	return out
}

func oleImages(p, ext string, load bool) ([]officeImage, error) {
	if st, err := os.Stat(p); err != nil || st.Size() > maxOLEBytes {
		return nil, err
	}
	var names []string
	switch {
	case wordExts(ext):
		names = []string{"Data", "1Table", "0Table", "WordDocument"}
	case ext == "xls" || ext == "xlt" || ext == "et" || ext == "ett":
		names = []string{"Workbook", "Book"}
	default:
		names = []string{"Pictures"}
	}
	streams, _, err := oleStreams(p, names...)
	if err != nil {
		return nil, err
	}
	var out []officeImage
	seen := map[[20]byte]bool{}
	emit := func(data []byte, e string) bool {
		if len(out) >= maxOfficeImages {
			return false
		}
		k := sha1.Sum(data)
		if seen[k] {
			return true
		}
		seen[k] = true
		cfg, err := decodeAnyConfig(data, e)
		if err != nil || !imageWorth(cfg.Width, cfg.Height) {
			return true
		}
		img := officeImage{label: "图片 " + strconv.Itoa(len(out)+1), ext: e}
		if load {
			img.data = data
		}
		out = append(out, img)
		return true
	}
	for _, n := range names {
		b := streams[n]
		if n == "Workbook" || n == "Book" {
			b = xlsDrawingGroup(b)
		}
		scanBlips(b, emit)
	}
	return out, nil
}

func wordExts(ext string) bool {
	switch ext {
	case "doc", "dot", "wps", "wpt":
		return true
	}
	return false
}

func decodeAnyConfig(b []byte, ext string) (image.Config, error) {
	return decodeConfig(b, strings.TrimPrefix(ext, "."))
}

// ---- 识别 ----

// imgTextCache 记下这个进程认过的图（按内容）：同一张图（比如每份文件里都有的带字的标志）不重复认。
var imgTextCache struct {
	sync.Mutex
	m map[[20]byte]string
}

func cachedImageText(k [20]byte) (string, bool) {
	imgTextCache.Lock()
	defer imgTextCache.Unlock()
	t, ok := imgTextCache.m[k]
	return t, ok
}

func cacheImageText(k [20]byte, t string) {
	imgTextCache.Lock()
	defer imgTextCache.Unlock()
	if imgTextCache.m == nil || len(imgTextCache.m) >= 4096 {
		imgTextCache.m = map[[20]byte]string{}
	}
	imgTextCache.m[k] = t
}

// withOfficeImages 给 Office 文件的提取结果补上图片里的字。没有 OCR 组件（普通队列）时只数有几张值得认的图：
// 有图时 NeedOCR，由调度排到 OCR 队列再认。
func withOfficeImages(p, ext string, h handler, res doc.Result, opt Options) doc.Result {
	if !opt.OfficeImages || !hasOfficeImages(h, ext) || res.NeedConvert ||
		(res.Status != doc.StatusOK && res.Status != doc.StatusNoContent) {
		return res
	}
	ocr := opt.OCR.Enabled()
	imgs, err := officeImages(p, h, ext, ocr)
	if err != nil || len(imgs) == 0 {
		return res
	}
	res.OCRPages = len(imgs)
	if !ocr {
		res.NeedOCR = true
		return res
	}
	tmp, err := os.MkdirTemp("", "zhaozhao-ocr-")
	if err != nil {
		return res
	}
	defer os.RemoveAll(tmp)
	var add strings.Builder
	off := utf8.RuneCountInString(res.Text)
	if off > 0 && !strings.HasSuffix(res.Text, "\n") {
		add.WriteString("\n")
		off++
	}
	var locs []doc.Loc
	got, failed := 0, ""
	for i, img := range imgs {
		opt.Progress("图片 %d/%d", i+1, len(imgs))
		k := sha1.Sum(img.data)
		text, ok := cachedImageText(k)
		if !ok {
			t1 := time.Now()
			text, err = ocrImageBytes(opt.OCR, tmp, "img"+strconv.Itoa(i+1), img)
			if err != nil {
				failed = err.Error()
				if errors.Is(err, errOCRDead) || errors.Is(err, errOCRTimeout) {
					break
				}
				continue
			}
			cacheImageText(k, text)
			logx.Debugf("OCR %s %s用时 %.1fs，识别出 %d 字", logx.P(p), img.label, time.Since(t1).Seconds(), utf8.RuneCountInString(text))
		}
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		got++
		locs = append(locs, doc.Loc{Off: off, Label: img.label})
		add.WriteString(text)
		add.WriteString("\n")
		off += utf8.RuneCountInString(text) + 1
	}
	if got > 0 {
		res.Text += add.String()
		res.Locs = append(res.Locs, locs...)
		res.OCR = true
		if res.Status == doc.StatusNoContent {
			res.Status, res.Err = doc.StatusOK, ""
		}
	}
	if failed != "" {
		logx.Debugf("%s 的图片 OCR 有失败的：%s", logx.P(p), failed)
	}
	return res
}

// ocrImageBytes 认一张图：JPEG、PNG 原样交给 OCR 组件，其他格式（BMP、GIF、TIFF）先转成组件认得的格式。
func ocrImageBytes(c OCRConfig, tmp, name string, img officeImage) (string, error) {
	data, e := img.data, img.ext
	if e != ".jpg" && e != ".png" {
		var m image.Image
		var err error
		if e == ".tif" {
			m, err = tiff.Decode(bytes.NewReader(data))
		} else {
			m, _, err = image.Decode(bytes.NewReader(data))
		}
		if err != nil {
			return "", nil // 解不开的图跳过
		}
		if data, e, err = ocrImageData(m); err != nil {
			return "", nil
		}
	}
	p, err := tempImage(tmp, name+e, data)
	if err != nil {
		return "", err
	}
	return ocrImage(c, p)
}

// countOfficeImages 只数 Office 文件里有几张值得认的图（Options.ImageCheck），结果的 OCRPages。
func countOfficeImages(p, ext string, h handler) doc.Result {
	if (h == hDocx || h == hXlsx || h == hPptx) && isOLE(p) {
		ext, h = map[handler]string{hDocx: "doc", hXlsx: "xls", hPptx: "ppt"}[h], hLegacy // 改了扩展名的老格式（加密的找不到图）
	}
	if !hasOfficeImages(h, ext) {
		return doc.Result{Status: doc.StatusOK}
	}
	imgs, _ := officeImages(p, h, ext, false)
	return doc.Result{Status: doc.StatusOK, OCRPages: len(imgs)}
}

// OfficeImageExt 说明这种扩展名的文件会认里面的图片。
func OfficeImageExt(ext string) bool {
	f, ok := formats[ext]
	return ok && hasOfficeImages(f.h, ext)
}

// OfficeImageExts 返回会认里面图片的 Office 文件扩展名。
func OfficeImageExts() []string {
	var out []string
	for ext, f := range formats {
		if hasOfficeImages(f.h, ext) {
			out = append(out, ext)
		}
	}
	sort.Strings(out)
	return out
}
