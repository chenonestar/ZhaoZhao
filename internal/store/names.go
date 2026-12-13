package store

import (
	"strings"
)

// NameSig 是文件表的签名（文件数和最大 id）：加入、删除、改名（删掉旧记录、插入新记录）都会改变它。
// 拼音搜文件名用它判断内存里的文件名表要不要重建。
func (d *DB) NameSig() (n, maxID int64, err error) {
	err = d.R.QueryRow(`SELECT count(*), ifnull(max(id),0) FROM files`).Scan(&n, &maxID)
	return
}

// EachName 逐个列出全部文件的 id 和文件名。
func (d *DB) EachName(fn func(id int64, name string)) error {
	rows, err := d.R.Query(`SELECT id, name FROM files`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var name string
		if err := rows.Scan(&id, &name); err != nil {
			return err
		}
		fn(id, name)
	}
	return rows.Err()
}

// FilesByIDs 取一批文件（不在索引里的跳过，顺序不定）。
func (d *DB) FilesByIDs(ids []int64) ([]File, error) {
	var out []File
	for len(ids) > 0 {
		n := min(len(ids), 500)
		args := make([]any, n)
		for i := range args {
			args[i] = ids[i]
		}
		rows, err := d.R.Query(`SELECT `+fileCols+` FROM files WHERE id IN (?`+strings.Repeat(",?", n-1)+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			f, err := scanFile(rows)
			if err != nil {
				rows.Close()
				return nil, err
			}
			out = append(out, f)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
		ids = ids[n:]
	}
	return out, nil
}
