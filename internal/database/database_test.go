package database

import (
	"encoding/base64"
	"path/filepath"
	"testing"

	"mailcat/internal/models"
)

// TestSubjectMigrationRunsOnce 验证 user_version 0→1 迁移把旧行主题解码一次，
// 且再次打开数据库或重复读取不会二次解码。
func TestSubjectMigrationRunsOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mailcat.db")

	first, err := NewDB(path)
	if err != nil {
		t.Fatalf("create database: %v", err)
	}

	// 内层编码字在第二次解码时会变成 hello，用它可以直接暴露重复解码。
	inner := "=?UTF-8?Q?hello?="
	encoded := "=?UTF-8?B?" + base64.StdEncoding.EncodeToString([]byte(inner)) + "?="
	row, err := first.SaveEmail(&models.EmailRequest{
		From:    "sender@example.com",
		To:      "receiver@example.com",
		Subject: encoded,
		Body:    "body",
	})
	if err != nil {
		t.Fatalf("save legacy email: %v", err)
	}

	// 模拟旧版本数据库：主题仍是编码字，且没有迁移版本标记。
	if _, err := first.conn.Exec("UPDATE emails SET subject = ? WHERE id = ?", encoded, row.ID); err != nil {
		t.Fatalf("reset subject: %v", err)
	}
	if _, err := first.conn.Exec("PRAGMA user_version = 0"); err != nil {
		t.Fatalf("reset user_version: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("close database: %v", err)
	}

	// 第一次重开：迁移应解码一次。
	second, err := NewDB(path)
	if err != nil {
		t.Fatalf("reopen database for migration: %v", err)
	}
	migrated, err := second.GetEmailByID(row.ID)
	if err != nil {
		t.Fatalf("read migrated email: %v", err)
	}
	if migrated.Subject != inner {
		t.Fatalf("migrated subject = %q, want %q", migrated.Subject, inner)
	}
	var version int
	if err := second.conn.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	if version != schemaVersion {
		t.Fatalf("user_version = %d, want %d", version, schemaVersion)
	}
	again, err := second.GetEmailByID(row.ID)
	if err != nil {
		t.Fatalf("read migrated email twice: %v", err)
	}
	if again.Subject != inner {
		t.Fatalf("subject changed between reads: %q", again.Subject)
	}
	if err := second.Close(); err != nil {
		t.Fatalf("close migrated database: %v", err)
	}

	// 第二次重开：版本已推进，不得再次解码。
	third, err := NewDB(path)
	if err != nil {
		t.Fatalf("reopen migrated database: %v", err)
	}
	defer third.Close()
	stable, err := third.GetEmailByID(row.ID)
	if err != nil {
		t.Fatalf("read stable email: %v", err)
	}
	if stable.Subject != inner {
		t.Fatalf("subject decoded again on reopen: got %q, want %q", stable.Subject, inner)
	}
}

// TestUserVersionIsTransactional 验证 PRAGMA user_version 与迁移数据处于同一事务：
// 回滚后版本号必须回到原值，否则崩溃会留下“已解码但版本已推进”的二次解码风险。
func TestUserVersionIsTransactional(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mailcat.db")
	db, err := NewDB(path)
	if err != nil {
		t.Fatalf("create database: %v", err)
	}
	defer db.Close()

	tx, err := db.conn.Begin()
	if err != nil {
		t.Fatalf("begin transaction: %v", err)
	}
	if _, err := tx.Exec("PRAGMA user_version = 5"); err != nil {
		t.Fatalf("set user_version in transaction: %v", err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatalf("rollback transaction: %v", err)
	}

	var version int
	if err := db.conn.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		t.Fatalf("read user_version: %v", err)
	}
	if version != schemaVersion {
		t.Fatalf("user_version after rollback = %d, want %d", version, schemaVersion)
	}
}
