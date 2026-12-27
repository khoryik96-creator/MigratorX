package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

func initExportSnapshot(db *sql.DB) error {
	_, err := db.Exec(`CREATE TABLE IF NOT EXISTS export_snapshot(id INTEGER PRIMARY KEY CHECK(id=1), workspace TEXT NOT NULL, revision INTEGER NOT NULL);
	INSERT OR IGNORE INTO export_snapshot VALUES(1,lower(hex(randomblob(16))),0)`)
	if err != nil {
		return err
	}
	for _, table := range []string{"blobs", "extractions", "extract_pilot", "extract_kinds", "extract_integrity", "extract_tasks", "extract_fetches", "extract_records", "extract_edges", "source_imports", "source_members", "source_rows"} {
		for _, op := range []string{"INSERT", "UPDATE", "DELETE"} {
			query := fmt.Sprintf("CREATE TRIGGER IF NOT EXISTS export_%s_%s AFTER %s ON %s BEGIN UPDATE export_snapshot SET revision=revision+1 WHERE id=1; END", table, op, op, table)
			if _, err := db.Exec(query); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Store) exportSnapshot() (string, error) {
	var prefix string
	var revision int64
	err := s.db.QueryRow(`SELECT workspace,revision FROM export_snapshot WHERE id=1`).Scan(&prefix, &revision)
	return taskKey(fmt.Sprintf("%s:%d", prefix, revision)), err
}

func (s *Store) validateExportLinks(ctx context.Context) error {
	var broken bool
	err := s.exportDB.QueryRowContext(ctx, `SELECT EXISTS (
		SELECT 1 FROM extract_tasks t LEFT JOIN blobs b ON b.id=t.blob_id WHERE t.blob_id IS NOT NULL AND b.id IS NULL
		UNION ALL SELECT 1 FROM extract_fetches f LEFT JOIN extract_tasks t ON t.id=f.task_id
			LEFT JOIN blobs b ON b.id=f.blob_id WHERE t.id IS NULL OR b.id IS NULL
		UNION ALL SELECT 1 FROM extract_records r LEFT JOIN blobs b ON b.id=r.blob_id WHERE b.id IS NULL
		UNION ALL SELECT 1 FROM extract_edges e LEFT JOIN blobs b ON b.id=e.blob_id WHERE b.id IS NULL
		UNION ALL SELECT 1 FROM source_imports i LEFT JOIN blobs b ON b.id=i.blob_id WHERE b.id IS NULL
		UNION ALL SELECT 1 FROM source_members m LEFT JOIN source_imports i ON i.id=m.import_id
			LEFT JOIN blobs b ON b.id=m.blob_id WHERE i.id IS NULL OR b.id IS NULL
		UNION ALL SELECT 1 FROM source_rows r LEFT JOIN source_members m ON m.id=r.member_id WHERE m.id IS NULL
	)`).Scan(&broken)
	if err != nil {
		return err
	}
	if broken {
		return errors.New("the export contains a missing source object or relationship")
	}
	return nil
}
