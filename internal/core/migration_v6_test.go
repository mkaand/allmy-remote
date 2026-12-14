package core

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
)

func TestExplicitSchema5Migration(t *testing.T) {
	ctx := context.Background()
	s, dir := testStore(t)
	if err := s.InitAdmin(ctx, "test-password-long"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"DROP TABLE terminal_helper_credentials",
		"INSERT INTO devices VALUES('linux','Linux',zeroblob(32),1,2,NULL,'linux','mini-pc')",
		"INSERT INTO devices VALUES('win','Revoked Windows',randomblob(32),3,4,5,'windows','desktop')",
		"INSERT INTO operator_sessions VALUES(randomblob(32),1,9999999999)",
		"INSERT INTO enrollment_grants VALUES(randomblob(32),'Pending grant',9999999999)",
		"PRAGMA user_version=5",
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
		t.Fatal("automatic schema migration accepted")
	}
	old, err := sql.Open("sqlite", filepath.Join(dir, "core.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	var version int
	if err := old.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 5 {
		old.Close()
		t.Fatal("refused startup changed schema")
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
		"SELECT count(*) FROM operator_sessions WHERE operator_id=1 AND expires_at=9999999999",
		"SELECT count(*) FROM enrollment_grants WHERE name='Pending grant' AND expires_at=9999999999",
		"SELECT count(*) FROM devices WHERE id='linux' AND name='Linux' AND credential_hash=zeroblob(32) AND created_at=1 AND last_seen=2 AND revoked_at IS NULL AND platform='linux' AND icon='mini-pc'",
		"SELECT count(*) FROM devices WHERE id='win' AND name='Revoked Windows' AND created_at=3 AND last_seen=4 AND revoked_at=5 AND platform='windows' AND icon='desktop'",
	} {
		var count int
		if err := next.db.QueryRow(query).Scan(&count); err != nil || count != 1 {
			t.Fatalf("migration preservation failed: %s: %d %v", query, count, err)
		}
	}
	if err := next.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 6 {
		t.Fatal("wrong migrated schema")
	}
	var count int
	if err := next.db.QueryRow("SELECT count(*) FROM terminal_helper_credentials").Scan(&count); err != nil || count != 0 {
		t.Fatal("migration unexpectedly granted elevated enrollment")
	}
	if _, err := next.db.Exec("INSERT INTO terminal_helper_credentials VALUES('linux',zeroblob(31))"); err == nil {
		t.Fatal("invalid credential hash accepted")
	}
	if _, err := next.db.Exec("INSERT INTO terminal_helper_credentials VALUES('missing',zeroblob(32))"); err == nil {
		t.Fatal("orphan credential accepted")
	}
	if _, err := next.db.Exec("INSERT INTO terminal_helper_credentials VALUES('linux',zeroblob(32))"); err != nil {
		t.Fatal(err)
	}
	if _, err := next.db.Exec("DELETE FROM devices WHERE id='linux'"); err != nil {
		t.Fatal(err)
	}
	if err := next.db.QueryRow("SELECT count(*) FROM terminal_helper_credentials").Scan(&count); err != nil || count != 0 {
		t.Fatal("device deletion did not cascade")
	}
}
