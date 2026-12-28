package store

import (
	"database/sql"
	"encoding/json"

	"github.com/raymondcsirak/hapm/internal/config"
)

// accessUser is how the database keeps a user. Its JSON form in config has no
// hash, so that the API cannot show it.
type accessUser struct {
	Name string `json:"name"`
	Hash string `json:"hash"`
}

func loadAccessLists(tx *sql.Tx) ([]config.AccessList, error) {
	lists := []config.AccessList{}
	err := each(tx, "SELECT id, name, rules, users, skip_password FROM access_lists ORDER BY id", func(rows *sql.Rows) error {
		l := config.AccessList{Users: []config.AccessUser{}}
		var rules, users string
		if err := rows.Scan(&l.ID, &l.Name, &rules, &users, &l.SkipPassword); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(rules), &l.Rules); err != nil {
			return err
		}
		var saved []accessUser
		if err := json.Unmarshal([]byte(users), &saved); err != nil {
			return err
		}
		for _, u := range saved {
			l.Users = append(l.Users, config.AccessUser{Name: u.Name, PasswordHash: u.Hash})
		}
		lists = append(lists, l)
		return nil
	})
	return lists, err
}

func saveAccessList(tx *sql.Tx, l config.AccessList) error {
	rules, err := json.Marshal(l.Rules)
	if err != nil {
		return err
	}
	users := []accessUser{}
	for _, u := range l.Users {
		users = append(users, accessUser{u.Name, u.PasswordHash})
	}
	saved, err := json.Marshal(users)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO access_lists (id, name, rules, users, skip_password) VALUES (?, ?, ?, ?, ?)",
		l.ID, l.Name, string(rules), string(saved), l.SkipPassword)
	return err
}
