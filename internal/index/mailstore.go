package index

import (
	"os"
	"time"

	"github.com/chenonestar/zhaozhao/internal/extract"
	"github.com/chenonestar/zhaozhao/internal/logx"
	"github.com/chenonestar/zhaozhao/internal/store"
)

// Outlook 数据文件（.pst/.ost）开着 Outlook 时一直在变，而且被 Outlook 独占着读不了。变了的不马上重新提取
// （扫描时跳过），等它 mailStoreQuiet 没再变、离上次提取也有 mailStoreGap 了再排队：几 GB 的文件不必每来
// 一封邮件就重读一遍，也不会一直排在队列里让电脑不睡眠。被 Outlook 占着的每 mailStoreRetry 再试一次
// （上次读出的邮件留着，照样能搜到）。
const (
	mailStoreQuiet      = 30 * time.Minute
	mailStoreGap        = 6 * time.Hour
	mailStoreRetry      = time.Hour
	mailStoreCheckEvery = 10 * time.Minute
)

// mailStoreDue：变了的 Outlook 数据文件现在该不该重新提取。
func mailStoreDue(mtime, indexedAt int64, now time.Time) bool {
	t := now.Unix()
	return t-mtime >= int64(mailStoreQuiet/time.Second) && t-indexedAt >= int64(mailStoreGap/time.Second)
}

// recheckMailStores 由后台整理每隔 mailStoreCheckEvery 调用一次。
func (m *Manager) recheckMailStores() {
	list, err := m.DB.MailStores()
	if err != nil {
		m.logf("复查 Outlook 数据文件失败: %v", err)
		return
	}
	now := time.Now()
	var retry []int64
	for _, s := range list {
		switch {
		case s.State == store.StatePending:
		case s.State == store.StateFailed && s.Err == extract.ErrMailStoreLocked.Error():
			if now.Unix()-s.IndexedAt >= int64(mailStoreRetry/time.Second) {
				retry = append(retry, s.ID)
			}
		case s.IndexedAt > 0:
			rt := m.getRoot(s.RootID)
			abs, online := m.AbsPath(s.VolumeID, s.RelPath)
			if rt == nil || rt.Paused || !online {
				continue
			}
			st, err := os.Stat(abs)
			if err != nil || st.Size() == s.Size && st.ModTime().Unix() == s.MTime {
				continue // 不在了的由扫描删除
			}
			if mailStoreDue(st.ModTime().Unix(), s.IndexedAt, now) {
				logx.Debugf("Outlook 数据文件有变化，重新提取：%s", logx.P(abs))
				m.enqueueScan(scanReq{rootID: s.RootID, sub: s.RelPath})
			}
		}
	}
	if len(retry) > 0 {
		if err := m.DB.Requeue(retry, prioFast); err != nil {
			m.logf("复查 Outlook 数据文件失败: %v", err)
			return
		}
		logx.Debugf("%d 个 Outlook 数据文件上次被 Outlook 占着，再试一次", len(retry))
		m.kick()
	}
}
