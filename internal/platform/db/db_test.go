package db_test

import (
	"context"
	"path/filepath"
	"testing"

	"craftmatrix/internal/platform/db"
	"craftmatrix/internal/platform/db/dbtest"
)

func TestOpenTwice(t *testing.T) {
	pool := dbtest.New(t) // creates the schema
	again, err := db.Open(context.Background(), pool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	// Every file has to be in the list that db.go runs.
	files, err := filepath.Glob("../../../contracts/db/0*.sql")
	if err != nil || len(files) == 0 {
		t.Fatal(files, err)
	}
	var n int
	if err := again.QueryRow(context.Background(), `SELECT count(*) FROM schema_migrations`).Scan(&n); err != nil || n != len(files) {
		t.Errorf("%d migrations ran, and there are %d files: %v", n, len(files), err)
	}
}
