package index

import (
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenonestar/zhaozhao/internal/doc"
	"github.com/chenonestar/zhaozhao/internal/extract"
	"github.com/chenonestar/zhaozhao/internal/store"
	"github.com/chenonestar/zhaozhao/internal/volume"
)

// copyPSTFixture 把 go-pst 模块自带的样本复制到 dir（样本随 go mod download 下载，不放进本仓库）。
func copyPSTFixture(t *testing.T, dir, name string) string {
	t.Helper()
	out, err := exec.Command("go", "env", "GOMODCACHE").Output()
	if err != nil {
		t.Skipf("找不到 Go 模块缓存：%v", err)
	}
	b, err := os.ReadFile(filepath.Join(strings.TrimSpace(string(out)), "github.com", "mooijtech", "go-pst", "v6@v6.0.2", "data", name))
	if err != nil {
		t.Skipf("没有 go-pst 的样本 %s（先 go mod download）", name)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMailStoreDue(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	at := func(d time.Duration) int64 { return now.Add(-d).Unix() }
	for _, c := range []struct {
		mtime, indexed time.Duration
		due            bool
	}{
		{time.Hour, 7 * time.Hour, true},
		{10 * time.Minute, 7 * time.Hour, false}, // 刚改过（Outlook 可能还开着）
		{time.Hour, 2 * time.Hour, false},        // 上次提取不久
		{mailStoreQuiet, mailStoreGap, true},
	} {
		if got := mailStoreDue(at(c.mtime), at(c.indexed), now); got != c.due {
			t.Errorf("改过 %v、提取过 %v：%v", c.mtime, c.indexed, got)
		}
	}
	if c := (Config{MaxOtherMB: 200}); c.sizeLimit("ost") < 1<<50 || c.sizeLimit("msg") != 200<<20 {
		t.Error("Outlook 数据文件不受大小上限")
	}
}

// Outlook 数据文件：邮件、附件按子项建索引（不受 200 MB 上限）；变了的等安静下来、离上次提取够久了才重新提取；
// 被 Outlook 占着时上次读出的邮件留着，过一阵再试。
func TestMailStoreIndexing(t *testing.T) {
	dir := t.TempDir()
	p := copyPSTFixture(t, dir, "support.pst")
	old := time.Now().Add(-2 * time.Hour).Truncate(time.Second)
	os.Chtimes(p, old, old)
	prov := &fakeProv{}
	prov.addKind("v1", "本地", dir, true, volume.KindLocal)
	e := newEnvWith(t, prov, `{"workers":1,"ocrWorkers":1,"legacyWorkers":1,"configVersion":2}`, nil)
	if _, err := e.m.AddRoot(dir); err != nil {
		t.Fatal(err)
	}
	e.waitIdle()
	pstRow := func() (f *store.File, children int) {
		t.Helper()
		var id int64
		if err := e.m.DB.R.QueryRow(`SELECT id FROM files WHERE inner='' AND name='support.pst'`).Scan(&id); err != nil {
			t.Fatal(err)
		}
		f, _ = e.m.DB.GetFile(id)
		e.m.DB.R.QueryRow(`SELECT count(*) FROM files WHERE inner<>'' AND rel_path=?`, f.RelPath).Scan(&children)
		return
	}
	f, n := pstRow()
	if f.State != store.StateDone || n != 19 {
		t.Fatalf("state=%d err=%q 子项 %d 个", f.State, f.Err, n)
	}
	var meta string
	e.m.DB.R.QueryRow(`SELECT meta FROM files WHERE inner='Drafts/Release 9.5.2'`).Scan(&meta)
	if !strings.Contains(meta, "support@hackingteam.com") {
		t.Fatalf("邮件的发件人等：%q", meta)
	}

	// 被 Outlook 占着：子项留着
	locked := doc.Result{Status: doc.StatusFailed, Err: extract.ErrMailStoreLocked.Error()}
	if err := e.m.DB.Tx(func(tx *sql.Tx) error { return e.m.writeOne(tx, e.m.prepare(*f, locked)) }); err != nil {
		t.Fatal(err)
	}
	if f, n := pstRow(); f.State != store.StateFailed || n != 19 {
		t.Fatalf("Outlook 占着：state=%d 子项 %d 个", f.State, n)
	}
	e.m.recheckMailStores()
	if f, _ := pstRow(); f.State != store.StateFailed {
		t.Fatal("刚试过的不马上再试")
	}
	e.m.DB.W.Exec(`UPDATE files SET indexed_at=? WHERE id=?`, time.Now().Add(-mailStoreRetry).Unix(), f.ID)
	e.m.recheckMailStores()
	e.waitIdle()
	if f, n := pstRow(); f.State != store.StateDone || n != 19 {
		t.Fatalf("过一阵再试：state=%d err=%q 子项 %d 个", f.State, f.Err, n)
	}

	// 改过了：刚提取过、刚改过的先不动
	touch := func(d time.Duration) int64 {
		tm := time.Now().Add(-d).Truncate(time.Second)
		os.Chtimes(p, tm, tm)
		return tm.Unix()
	}
	touch(0)
	e.m.RescanRoot(f.RootID)
	e.waitIdle()
	f, _ = pstRow()
	if f.State != store.StateDone || f.MTime != old.Unix() {
		t.Fatalf("刚改过的不该重新提取：%+v", f)
	}
	mt := touch(time.Hour)
	e.m.recheckMailStores()
	e.waitIdle()
	if f2, _ := pstRow(); f2.MTime == mt {
		t.Fatal("离上次提取不到 6 小时，不该重新提取")
	}
	e.m.DB.W.Exec(`UPDATE files SET indexed_at=? WHERE id=?`, time.Now().Add(-mailStoreGap).Unix(), f.ID)
	e.m.recheckMailStores()
	time.Sleep(300 * time.Millisecond)
	e.waitIdle()
	var at int64
	e.m.DB.R.QueryRow(`SELECT indexed_at FROM files WHERE id=?`, f.ID).Scan(&at)
	if f2, n := pstRow(); f2.MTime != mt || f2.State != store.StateDone || n != 19 || time.Now().Unix()-at > 60 {
		t.Fatalf("该重新提取了：%+v 子项 %d 个", f2, n)
	}
}
