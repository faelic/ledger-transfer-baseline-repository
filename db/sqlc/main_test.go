package db

import (
	"context"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

var testQueries *Queries
var testStore Store
var testDB *pgxpool.Pool

func TestMain(m *testing.M) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	testDBSource := os.Getenv("DB_TEST_SOURCE")
	if testDBSource == "" {
		testDBSource = os.Getenv("DB_SOURCE")
	}
	poolConfig, err := pgxpool.ParseConfig(testDBSource)
	if err != nil {
		log.Fatalf("invalid test database configuration: %v", err)
	}
	if !strings.HasSuffix(poolConfig.ConnConfig.Database, "_test") {
		log.Fatalf(
			"refusing to run database tests against %q; DB_SOURCE must use a dedicated *_test database",
			poolConfig.ConnConfig.Database,
		)
	}

	poolConfig.MaxConns = 16
	connPool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		log.Fatalf("could not create database test pool: %v", err)
	}

	if err := connPool.Ping(ctx); err != nil {
		log.Fatalf("test database is unreachable: %v", err)
	}

	defer connPool.Close()

	testDB = connPool
	testQueries = New(testDB)
	testStore = NewStore(testDB)

	code := m.Run()
	testDB.Close()

	os.Exit(code)
}
