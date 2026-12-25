package main

import (
	"context"
	"os"
	"path/filepath"
	"time"
)

const keepBackups = 7

// backup [Private]: saves a copy of the SQLite database and keeps the newest 7.
func (a *app) backup(ctx context.Context) error {
	dir := filepath.Join(a.dataDir, "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	name := filepath.Join(dir, "app-"+time.Now().UTC().Format("20060102-150405")+".db")
	// The .part name keeps a half written copy out of the list.
	part := name + ".part"
	if err := os.Remove(part); err != nil && !os.IsNotExist(err) {
		return err
	}
	if _, err := a.db.DB.ExecContext(ctx, "VACUUM INTO ?", part); err != nil {
		return err
	}
	if err := os.Rename(part, name); err != nil {
		return err
	}
	// Sorted by name, so the oldest is first.
	files, err := filepath.Glob(filepath.Join(dir, "app-*.db"))
	if err != nil {
		return err
	}
	for len(files) > keepBackups {
		if err := os.Remove(files[0]); err != nil {
			return err
		}
		files = files[1:]
	}
	return nil
}
