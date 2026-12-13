package store

import (
	"database/sql"
	"strings"
)

// 「检查 Office 文件里的图片」（0.2.21）：0.2.20 及以前索引的 Office 文件没认里面的图片。img_check 为 0 的是没认过
// 图片的（以前索引的、复用了以前的提取结果的：移动、改名、内容相同的文件，设置里关着认图片时索引的），逐个数一下
// 有几张值得认的图（img_check：1 没有或已经认过，2 有，ocr_pages 记下张数），用户确认后把有图的排进 OCR 队列。

func extList(exts []string) string {
	q := make([]string, len(exts))
	for i, e := range exts {
		q[i] = "'" + strings.ReplaceAll(e, "'", "") + "'"
	}
	return "(" + strings.Join(q, ",") + ")"
}

// imgCond 选出索引好的顶层 Office 文件（排队中的、OCR 识别过的不算）。
func imgCond(exts []string) string {
	return `inner='' AND ext IN ` + extList(exts) + ` AND state IN (1,4) AND indexed_at>0 AND ocr=0`
}

// SetImageChecked 记下文件建索引时认过图片了（img_check=1）。
func SetImageChecked(tx *sql.Tx, id int64) error {
	_, err := tx.Exec(`UPDATE files SET img_check=1 WHERE id=? AND img_check<>1`, id)
	return err
}

// CountImageCandidates 返回还没查过图片的文件数。
func (d *DB) CountImageCandidates(exts []string) (n int64, err error) {
	err = d.R.QueryRow(`SELECT count(*) FROM files WHERE ` + imgCond(exts) + ` AND img_check=0`).Scan(&n)
	return
}

// ImageCandidates 按编号顺序取编号大于 after 的最多 limit 个还没查过图片的文件。
func (d *DB) ImageCandidates(exts []string, after int64, limit int) ([]File, error) {
	rows, err := d.R.Query(`SELECT `+fileCols+` FROM files WHERE `+imgCond(exts)+` AND img_check=0 AND id>? ORDER BY id LIMIT ?`, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []File
	for rows.Next() {
		f, err := scanFile(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// SetImageCheck 记下文件查过了：有 n 张值得认的图（0 为没有）。
func (d *DB) SetImageCheck(id int64, n int) error {
	if n <= 0 {
		_, err := d.W.Exec(`UPDATE files SET img_check=1 WHERE id=?`, id)
		return err
	}
	_, err := d.W.Exec(`UPDATE files SET img_check=2, ocr_pages=? WHERE id=?`, n, id)
	return err
}

// ImagesFound 返回查出有图、还没排进 OCR 队列的文件数和图片张数。
func (d *DB) ImagesFound(exts []string) (files, images int64, err error) {
	err = d.R.QueryRow(`SELECT count(*), COALESCE(SUM(ocr_pages),0) FROM files WHERE `+imgCond(exts)+` AND img_check=2`).Scan(&files, &images)
	return
}

// QueueImagesFound 把查出有图的文件排进 OCR 队列（旧文字保留到识别完成时替换），返回排了几个。
func (d *DB) QueueImagesFound(exts []string, prioOCR int) (int64, error) {
	r, err := d.W.Exec(`UPDATE files SET state=0, err='', indexed_at=0, prio=? WHERE `+imgCond(exts)+` AND img_check=2`, prioOCR)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}
