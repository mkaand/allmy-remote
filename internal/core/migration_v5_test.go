package core

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestExplicitSchema4Migration(t *testing.T) {
	ctx := context.Background()
	s, dir := testStore(t)
	if err := s.InitAdmin(ctx, "test-password-long"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"DROP TABLE terminal_helper_credentials",
		"DROP TABLE devices",
		"CREATE TABLE devices (id TEXT PRIMARY KEY NOT NULL, name TEXT NOT NULL, credential_hash BLOB UNIQUE NOT NULL, created_at INTEGER NOT NULL, last_seen INTEGER, revoked_at INTEGER, platform TEXT NOT NULL DEFAULT 'mock' CHECK (platform IN ('mock','windows')), icon TEXT NOT NULL DEFAULT 'auto' CHECK (icon IN ('auto','desktop','laptop','macbook','mac','linux','windows','mini-pc','server','raspberry-pi','phone','tablet')))",
		"INSERT INTO devices VALUES('win','Windows',zeroblob(32),1,2,NULL,'windows','mini-pc')",
		"INSERT INTO devices VALUES('mock','Revoked',randomblob(32),3,4,5,'mock','auto')",
		"INSERT INTO enrollment_grants VALUES(randomblob(32),'Pending grant',9999999999)",
		"PRAGMA user_version=4",
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if unexpected, err := OpenStore(ctx, dir); err == nil {
		unexpected.Close()
		t.Fatal("automatic migration accepted")
	}
	old, err := sql.Open("sqlite", filepath.Join(dir, "core.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	var version int
	if err := old.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 4 {
		old.Close()
		t.Fatal("schema changed on refused startup")
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	if err := MigrateStore(ctx, dir); err != nil {
		t.Fatal(err)
	}
	next, err := OpenStore(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	for _, query := range []string{
		"SELECT count(*) FROM operators",
		"SELECT count(*) FROM enrollment_grants",
		"SELECT count(*) FROM devices WHERE id='win' AND name='Windows' AND credential_hash=zeroblob(32) AND created_at=1 AND last_seen=2 AND revoked_at IS NULL AND platform='windows' AND icon='mini-pc'",
		"SELECT count(*) FROM devices WHERE id='mock' AND name='Revoked' AND created_at=3 AND last_seen=4 AND revoked_at=5 AND platform='mock' AND icon='auto'",
	} {
		var got int
		if err := next.db.QueryRow(query).Scan(&got); err != nil || got != 1 {
			t.Fatalf("migration invariant failed: %s: %d %v", query, got, err)
		}
	}
	var count int
	if err := next.db.QueryRow("SELECT count(*) FROM devices").Scan(&count); err != nil || count != 2 {
		t.Fatal("device count changed")
	}
	if _, err := next.db.Exec("INSERT INTO devices(id,name,credential_hash,created_at,platform) VALUES('linux','Linux',randomblob(32),6,'linux')"); err != nil {
		t.Fatal(err)
	}
	if _, err := next.db.Exec("INSERT INTO devices(id,name,credential_hash,created_at,platform) VALUES('bad','Bad',randomblob(32),6,'other')"); err == nil {
		t.Fatal("unknown platform accepted")
	}
}
