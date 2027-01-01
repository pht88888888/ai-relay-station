package store

import "time"

// Announcement 一条公告。Level 只影响前端配色，不做业务判断。
type Announcement struct {
	ID        int64  `json:"id"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Level     string `json:"level"`
	Status    int    `json:"status"` // 1=已发布 0=草稿 2=已下线
	Pinned    bool   `json:"pinned"`
	ExpiresAt int64  `json:"expires_at"`
	CreatedBy int64  `json:"created_by"`
	CreatedAt int64  `json:"created_at"`
	UpdatedAt int64  `json:"updated_at"`
	// 以下字段只在特定查询里填
	Read      bool  `json:"read,omitempty"`
	ReadCount int64 `json:"read_count,omitempty"`
}

const announcementCols = `id,title,body,level,status,pinned,expires_at,created_by,created_at,updated_at`

func scanAnnouncement(sc interface{ Scan(...any) error }) (Announcement, error) {
	var a Announcement
	var pinned int
	err := sc.Scan(&a.ID, &a.Title, &a.Body, &a.Level, &a.Status, &pinned,
		&a.ExpiresAt, &a.CreatedBy, &a.CreatedAt, &a.UpdatedAt)
	a.Pinned = pinned == 1
	return a, err
}

// LiveAnnouncements 返回对用户可见的公告（已发布且未过期），并带上该用户的已读状态。
func (s *Store) LiveAnnouncements(userID int64) ([]Announcement, error) {
	now := time.Now().Unix()
	rows, err := s.db.Query(`select `+announcementCols+` from announcements
		where status=1 and (expires_at=0 or expires_at>?)
		order by pinned desc, created_at desc, id desc`, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Announcement{}
	for rows.Next() {
		a, err := scanAnnouncement(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	read := map[int64]bool{}
	rr, err := s.db.Query(`select announcement_id from announcement_reads where user_id=?`, userID)
	if err != nil {
		return nil, err
	}
	defer rr.Close()
	for rr.Next() {
		var id int64
		if err := rr.Scan(&id); err != nil {
			return nil, err
		}
		read[id] = true
	}
	for i := range out {
		out[i].Read = read[out[i].ID]
	}
	return out, rr.Err()
}

// AllAnnouncements 管理端列表，含草稿，并统计已读人数。
func (s *Store) AllAnnouncements() ([]Announcement, error) {
	rows, err := s.db.Query(`select ` + announcementCols + `,
		(select count(*) from announcement_reads r where r.announcement_id=announcements.id)
		from announcements order by status=1 desc, pinned desc, created_at desc, id desc`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Announcement{}
	for rows.Next() {
		var a Announcement
		var pinned int
		if err := rows.Scan(&a.ID, &a.Title, &a.Body, &a.Level, &a.Status, &pinned,
			&a.ExpiresAt, &a.CreatedBy, &a.CreatedAt, &a.UpdatedAt, &a.ReadCount); err != nil {
			return nil, err
		}
		a.Pinned = pinned == 1
		out = append(out, a)
	}
	return out, rows.Err()
}

// SaveAnnouncement id=0 时新建，否则更新；返回最终 id。
func (s *Store) SaveAnnouncement(a Announcement) (int64, error) {
	now := time.Now().Unix()
	pinned := 0
	if a.Pinned {
		pinned = 1
	}
	if a.ID == 0 {
		res, err := s.w.Exec(`insert into announcements(title,body,level,status,pinned,expires_at,created_by,created_at,updated_at)
			values(?,?,?,?,?,?,?,?,?)`,
			a.Title, a.Body, a.Level, a.Status, pinned, a.ExpiresAt, a.CreatedBy, now, now)
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}
	_, err := s.w.Exec(`update announcements set title=?,body=?,level=?,status=?,pinned=?,expires_at=?,updated_at=? where id=?`,
		a.Title, a.Body, a.Level, a.Status, pinned, a.ExpiresAt, now, a.ID)
	return a.ID, err
}

func (s *Store) DeleteAnnouncement(id int64) error {
	tx, err := s.w.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`delete from announcement_reads where announcement_id=?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`delete from announcements where id=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// MarkAnnouncementsRead ids 为空表示「全部已读」。
func (s *Store) MarkAnnouncementsRead(userID int64, ids []int64) error {
	now := time.Now().Unix()
	tx, err := s.w.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if len(ids) == 0 {
		if _, err := tx.Exec(`insert or ignore into announcement_reads(user_id,announcement_id,read_at)
			select ?, id, ? from announcements where status=1`, userID, now); err != nil {
			return err
		}
		return tx.Commit()
	}
	for _, id := range ids {
		if _, err := tx.Exec(`insert or replace into announcement_reads(user_id,announcement_id,read_at) values(?,?,?)`,
			userID, id, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}
