package store

// MailStore 是一个 Outlook 数据文件（.pst/.ost）的索引记录。
type MailStore struct {
	ID, RootID   int64
	VolumeID     string
	RelPath, Err string
	Size, MTime  int64
	State        int
	IndexedAt    int64
}

// MailStores 返回全部 Outlook 数据文件（条件和部分索引 files_mailstore 一致，不扫整张表）。
func (d *DB) MailStores() ([]MailStore, error) {
	rows, err := d.R.Query(`SELECT id,root_id,volume_id,rel_path,err,size,mtime,state,indexed_at FROM files
		WHERE inner='' AND ext IN ('pst','ost')`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MailStore
	for rows.Next() {
		var s MailStore
		if err := rows.Scan(&s.ID, &s.RootID, &s.VolumeID, &s.RelPath, &s.Err, &s.Size, &s.MTime, &s.State, &s.IndexedAt); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
