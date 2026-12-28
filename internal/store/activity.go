package store

import (
	"context"
	"database/sql"
	"time"
)

const keepActivity = 1000

// Activity is something that a person did, or tried to.
type Activity struct {
	ID       int       `json:"id"`
	Time     time.Time `json:"time"`
	Username string    `json:"username"` // empty if unknown
	Address  string    `json:"address"`
	Action   string    `json:"action"`
}

// Log records an activity. Config changes are recorded by Change instead.
func (s *Store) Log(ctx context.Context, username, address, action string) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec("INSERT INTO activity (created_at, username, address, action) VALUES (?, ?, ?, ?)",
			time.Now().Unix(), username, address, action)
		if err != nil {
			return err
		}
		_, err = tx.Exec("DELETE FROM activity WHERE id <= (SELECT max(id) FROM activity) - ?", keepActivity)
		return err
	})
}

// Activities returns the latest ones, newest first.
func (s *Store) Activities(ctx context.Context) ([]Activity, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, created_at, username, address, action FROM activity ORDER BY id DESC LIMIT 200")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Activity{}
	for rows.Next() {
		var a Activity
		var created int64
		if err := rows.Scan(&a.ID, &created, &a.Username, &a.Address, &a.Action); err != nil {
			return nil, err
		}
		a.Time = time.Unix(created, 0).UTC()
		list = append(list, a)
	}
	return list, rows.Err()
}
