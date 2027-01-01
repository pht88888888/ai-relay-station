package main

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
	_ "modernc.org/sqlite"
	"relay/internal/auth"
)

func main() {
	db, err := sql.Open("sqlite", "/mnt/data/relay/data/relay.db")
	if err != nil { panic(err) }
	defer db.Close()
	tx, err := db.Begin()
	if err != nil { panic(err) }
	defer tx.Rollback()
	var group string
	if err := tx.QueryRow(`select value from options where key='default.group'`).Scan(&group); err != nil { panic(err) }
	username, password, email := "2844429088", "Chuyiming666", strings.ToLower("2844429088@qq.com")
	var n int
	if err := tx.QueryRow(`select count(*) from users where username=? or lower(email)=?`, username, email).Scan(&n); err != nil { panic(err) }
	if n > 0 { panic("account exists") }
	hash, err := auth.HashPassword(password)
	if err != nil { panic(err) }
	res, err := tx.Exec(`insert into users(username,password,display_name,email,role,status,balance,"group",aff_code,created_at)
		values(?,?,?,?,1,1,0,?,?,?)`, username, hash, username, email, group, auth.RandomKey(4), time.Now().Unix())
	if err != nil { panic(err) }
	if err := tx.Commit(); err != nil { panic(err) }
	id, _ := res.LastInsertId()
	fmt.Printf("inserted id=%d username=%s email=%s group=%s\n", id, username, email, group)
}
