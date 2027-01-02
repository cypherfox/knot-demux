// Package testdb gives each test its own database on a real Postgres server.
package testdb

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"
)

// Image matches the Postgres version the e2e harness deploys.
const Image = "postgres:18-alpine"

var counter atomic.Int64

// server starts one container per test binary. Testcontainers' reaper removes
// it when the test process ends. TEST_DATABASE_URL uses an existing server
// instead; its user must be allowed to create databases and roles.
var server = sync.OnceValues(func() (string, error) {
	if u := os.Getenv("TEST_DATABASE_URL"); u != "" {
		return u, nil
	}
	// Docker Desktop forwards the port a little late, and now and then never.
	// Then another container helps.
	var err error
	for range 3 {
		var dbURL string
		if dbURL, err = startContainer(); err == nil {
			return dbURL, nil
		}
		fmt.Fprintln(os.Stderr, "testdb: postgres did not start:", err)
	}
	return "", err
})

func startContainer() (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	c, err := postgres.Run(ctx, Image,
		postgres.WithUsername("postgres"),
		postgres.WithPassword("postgres"),
		// Many parallel tests run one or two servers each.
		testcontainers.WithCmdArgs("-c", "max_connections=500"),
		testcontainers.WithWaitStrategy(
			wait.ForLog("database system is ready to accept connections").WithOccurrence(2),
			wait.ForListeningPort("5432/tcp").WithStartupTimeout(15*time.Second)),
	)
	if err != nil {
		_ = testcontainers.TerminateContainer(c)
		return "", err
	}
	return c.ConnectionString(ctx, "sslmode=disable")
}

// New creates an empty database and returns its URL. The URL's role owns the
// database but, as in production, is no superuser: row-level security does not
// apply to those. Drop removes the database at once, even while it is in use;
// it also runs when the test ends.
func New(t *testing.T) (dbURL string, drop func()) {
	t.Helper()
	admin, name := create(t)
	drop = func() {
		exec(t, admin, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		exec(t, admin, "DROP ROLE IF EXISTS "+name)
	}
	t.Cleanup(drop)
	return locate(t, admin, name, url.UserPassword(name, "test")), drop
}

// Superuser creates an empty database and returns its URL for a superuser.
func Superuser(t *testing.T) (dbURL string) {
	t.Helper()
	admin, name := create(t)
	t.Cleanup(func() {
		exec(t, admin, "DROP DATABASE "+name+" WITH (FORCE)")
		exec(t, admin, "DROP ROLE "+name)
	})
	return locate(t, admin, name, nil)
}

// create makes a database and a role of the same name that owns it.
func create(t *testing.T) (admin, name string) {
	t.Helper()
	admin, err := server()
	if err != nil {
		t.Fatalf("start postgres: %v", err)
	}
	name = fmt.Sprintf("test_%d_%d", os.Getpid(), counter.Add(1))
	exec(t, admin, "CREATE ROLE "+name+" LOGIN PASSWORD 'test'")
	exec(t, admin, "CREATE DATABASE "+name+" OWNER "+name)
	return admin, name
}

// locate points the admin URL to another database and, if given, role.
func locate(t *testing.T, admin, name string, role *url.Userinfo) string {
	t.Helper()
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	if role != nil {
		u.User = role
	}
	return u.String()
}

func exec(t *testing.T, dbURL, sql string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect to postgres: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, sql); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}
