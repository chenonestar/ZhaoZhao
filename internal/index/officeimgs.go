package index

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/chenonestar/zhaozhao/internal/doc"
	"github.com/chenonestar/zhaozhao/internal/extract"
	"github.com/chenonestar/zhaozhao/internal/logx"
	"github.com/chenonestar/zhaozhao/internal/worker"
)

// 0.2.21 起也认 Word、Excel、PPT、WPS 文件里的图片（扫描件、截图）：建索引时有够大的图的文件，文字先进索引，
// 再排到 OCR 队列认图片，建完记下认过了（img_check=1）。没认过的（0.2.20 及以前索引的，复用了以前提取结果的
// 移动、改名、内容相同的文件，关着这个设置时索引的）用「检查 Office 文件里的图片」找出来：逐个打开数一下有几张
// 值得认的图（不认，每个文件几毫秒到几十毫秒），查完显示有图的文件数、图片张数和估计用时，用户确认后才排进
// OCR 队列。

// ImageCheckState 是检查 Office 文件里的图片的进度和结果。
type ImageCheckState struct {
	Running    bool   `json:"running"`
	Done       int    `json:"done"`
	Total      int    `json:"total"`
	Candidates int64  `json:"candidates"` // 还没查的文件数
	Files      int64  `json:"files"`      // 查出有图、等确认的文件数
	Images     int64  `json:"images"`     // 其中值得认的图片张数
	EtaSec     int64  `json:"etaSec"`     // 估计认完这些图要多久（秒，按一张图一页算），0 为不知道
	Queued     int64  `json:"queued"`     // 刚排进 OCR 队列的文件数
	On         bool   `json:"on"`         // 设置里打开了认 Office 文件里的图片
	Err        string `json:"err,omitempty"`
}

type imageChecker struct {
	mu     sync.Mutex
	state  ImageCheckState
	cancel context.CancelFunc
}

// ImageCheck 返回检查 Office 文件里的图片的进度和结果。
func (m *Manager) ImageCheck() ImageCheckState {
	t := &m.imgChk
	t.mu.Lock()
	st := t.state
	t.mu.Unlock()
	st.On = m.Config().OfficeImageOCR
	if !st.On {
		return st
	}
	exts := extract.OfficeImageExts()
	st.Candidates, _ = m.DB.CountImageCandidates(exts)
	st.Files, st.Images, _ = m.DB.ImagesFound(exts)
	st.EtaSec = m.imageEta(st.Images)
	return st
}

// imageEta 估计认 n 张图要多久（秒）：按最近的 OCR 速度，没有时按本机测速，一张图算一页（图一般比扫描页小，
// 实际会快一些）。
func (m *Manager) imageEta(n int64) int64 {
	if n <= 0 {
		return 0
	}
	m.ocr.mu.Lock()
	perMin := m.ocr.rate.perMin()
	if perMin <= 0 {
		if p, ok := m.ocrBenchLocked().best(); ok {
			perMin = p.PerMin
		}
	}
	m.ocr.mu.Unlock()
	if perMin <= 0 {
		return 0
	}
	return int64(float64(n) / perMin * 60)
}

// CancelImageCheck 停止检查（已查过的不会再查）。
func (m *Manager) CancelImageCheck() {
	t := &m.imgChk
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cancel != nil {
		t.cancel()
	}
}

// StartImageCheck 在后台数 0.2.20 及以前索引的 Office 文件里有几张值得认的图（不排队，查完等确认）。
func (m *Manager) StartImageCheck() error {
	if !m.ocrAvailable() || !m.Config().OCREnabled {
		return fmt.Errorf("OCR 组件没有安装或 OCR 已关闭")
	}
	if !m.Config().OfficeImageOCR {
		return fmt.Errorf("设置里没有打开「认 Office 文件里的图片」")
	}
	total, err := m.DB.CountImageCandidates(extract.OfficeImageExts())
	if err != nil {
		return err
	}
	if total == 0 {
		return fmt.Errorf("没有要查的文件：以前索引的 Office 文件都查过了")
	}
	t := &m.imgChk
	t.mu.Lock()
	if t.state.Running {
		t.mu.Unlock()
		return fmt.Errorf("正在检查")
	}
	ctx, cancel := context.WithCancel(m.ctx)
	t.cancel = cancel
	t.state = ImageCheckState{Running: true, Total: int(total)}
	t.mu.Unlock()
	m.logf("开始检查 Office 文件里的图片：以前索引的 %d 个 Office 文件", total)
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		defer cancel()
		err := m.runImageCheck(ctx)
		t.mu.Lock()
		t.state.Running, t.cancel = false, nil
		if err != nil && ctx.Err() == nil {
			t.state.Err = err.Error()
		}
		done := t.state.Done
		t.mu.Unlock()
		files, images, _ := m.DB.ImagesFound(extract.OfficeImageExts())
		m.logf("检查 Office 文件里的图片%s：查了 %d 个文件，%d 个有值得认的图（共 %d 张），等确认后排进 OCR 队列",
			map[bool]string{true: "（中途停止）", false: "完成"}[ctx.Err() != nil], done, files, images)
	}()
	return nil
}

// QueueImageCheck 把查出有图的文件排进 OCR 队列（用户确认后）。
func (m *Manager) QueueImageCheck() (int64, error) {
	if !m.ocrAvailable() || !m.Config().OCREnabled {
		return 0, fmt.Errorf("OCR 组件没有安装或 OCR 已关闭")
	}
	n, err := m.DB.QueueImagesFound(extract.OfficeImageExts(), prioOCR)
	if err != nil {
		return 0, err
	}
	m.imgChk.mu.Lock()
	m.imgChk.state.Queued = n
	m.imgChk.mu.Unlock()
	m.logf("Office 文件里的图片：%d 个文件排进 OCR 队列", n)
	if n > 0 {
		m.kick()
	}
	return n, nil
}

// imageCheckRunner 数一个 Office 文件里有几张值得认的图（测试里换成模拟的）。
var imageCheckRunner = func(m *Manager, ctx context.Context, path, ext string) doc.Result {
	o := extract.DefaultOptions()
	o.ImageCheck = true
	return m.Pool.Run(ctx, path, ext, o, worker.Timeouts{Total: 2 * time.Minute}, nil)
}

func (m *Manager) runImageCheck(ctx context.Context) error {
	offline := map[string]bool{}
	for _, v := range m.offlineVolumes() {
		offline[v] = true
	}
	exts := extract.OfficeImageExts()
	var after int64
	for ctx.Err() == nil {
		fs, err := m.DB.ImageCandidates(exts, after, 200)
		if err != nil {
			return err
		}
		if len(fs) == 0 {
			return nil
		}
		for _, f := range fs {
			if ctx.Err() != nil {
				return nil
			}
			after = f.ID
			path, _ := m.AbsPath(f.VolumeID, f.RelPath)
			if offline[f.VolumeID] || path == "" {
				continue // 所在的盘没接上：下次再查
			}
			n := 0
			if m.ocrEnabled(m.getRoot(f.RootID)) { // 这个位置关了 OCR：当作没有图（建索引时也不会认）
				res := imageCheckRunner(m, ctx, path, f.Ext)
				if ctx.Err() != nil {
					return nil
				}
				if res.Status != doc.StatusOK && res.Status != doc.StatusNoContent {
					logx.Debugf("检查 %s 里的图片：%s", logx.P(path), res.Err) // 打不开的下次再查
					continue
				}
				n = res.OCRPages
			}
			if err := m.DB.SetImageCheck(f.ID, n); err != nil {
				return err
			}
			if n > 0 {
				logx.Debugf("%s 里有 %d 张值得认的图", logx.P(path), n)
			}
			m.imgChk.mu.Lock()
			m.imgChk.state.Done++
			m.imgChk.mu.Unlock()
		}
	}
	return nil
}
