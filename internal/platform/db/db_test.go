package db_test

import (
	"context"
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
	var n int
	if err := again.QueryRow(context.Background(), `SELECT count(*) FROM schema_migrations`).Scan(&n); err != nil || n != 12 {
		t.Errorf("%d migrations, %v", n, err)
	}
}
