package integration

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"frametide/internal/platform/snowflake"
	"frametide/internal/user"
	userpg "frametide/internal/user/postgres"
)

// This test owns a disposable server. It never accepts an existing database DSN.
func TestUsernameOwnership(t *testing.T) {
	if os.Getenv("FT_TEST_USERS") != "1" {
		t.Skip("set FT_TEST_USERS=1 to run with temporary PostgreSQL")
	}
	db := temporaryDB(t)
	ctx := t.Context()
	password := uuid.NewString()
	ids, err := snowflake.New(0)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := user.NewService(userpg.NewRepository(db), ids)
	if err != nil {
		t.Fatal(err)
	}

	for _, prefix := range []string{"standard", "without_index"} {
		t.Run(prefix, func(t *testing.T) {
			if prefix == "without_index" {
				for _, q := range []string{"DROP INDEX users_username_key", "ALTER TABLE users ALTER COLUMN created_at DROP DEFAULT"} {
					if err := db.Exec(q).Error; err != nil {
						t.Fatal(err)
					}
				}
			}
			race := func(fn func(int) error) {
				t.Helper()
				results := make(chan error, 2)
				start := make(chan struct{})
				for i := range 2 {
					go func() { <-start; results <- fn(i) }()
				}
				close(start)
				var won, conflict int
				for range 2 {
					err := <-results
					if err == nil {
						won++
					} else if errors.Is(err, user.ErrUsernameTaken) {
						conflict++
					} else {
						t.Errorf("unexpected result: %v", err)
					}
				}
				if won != 1 || conflict != 1 {
					t.Fatalf("winner=%d conflict=%d", won, conflict)
				}
			}
			name := prefix + "_name"
			names := []string{name, strings.ToUpper(name)}
			race(func(i int) error { _, err := svc.Register(ctx, names[i], password); return err })
			var count int64
			if err := db.Raw("SELECT count(*) FROM users WHERE lower(username)=?", name).Scan(&count).Error; err != nil || count != 1 {
				t.Fatalf("rows=%d err=%v", count, err)
			}
			a, err := svc.Authenticate(ctx, name, password)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.Rename(ctx, a.ID, names[1]); err != nil {
				t.Fatal(err)
			}
			b, err := svc.Register(ctx, prefix+"_other", password)
			if err != nil {
				t.Fatal(err)
			}
			race(func(i int) error { _, err := svc.Rename(ctx, []int64{a.ID, b.ID}[i], names[i]+"_new"); return err })
		})
	}
}

func temporaryDB(t *testing.T) *gorm.DB {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	t.Cleanup(cancel)
	password := uuid.NewString()
	run := exec.CommandContext(ctx, "docker", "run", "--rm", "-d", "-p", "127.0.0.1::5432", "-e", "POSTGRES_PASSWORD", "postgres:18.6")
	run.Env = append(os.Environ(), "POSTGRES_PASSWORD="+password)
	out, err := run.Output()
	if err != nil {
		t.Fatal(err)
	}
	container := strings.TrimSpace(string(out))
	t.Cleanup(func() {
		if err := exec.Command("docker", "stop", "--timeout", "3", container).Run(); err != nil {
			t.Error(err)
		}
	})
	addr, err := exec.CommandContext(ctx, "docker", "port", container, "5432/tcp").Output()
	if err != nil {
		t.Fatal(err)
	}
	dsn := "postgres://postgres:" + password + "@" + strings.TrimSpace(string(addr)) + "/postgres?sslmode=disable"
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{DisableAutomaticPing: true, Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal("cannot open test database")
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	for pool.PingContext(ctx) != nil {
		if ctx.Err() != nil {
			t.Fatal("test server did not start")
		}
		time.Sleep(100 * time.Millisecond)
	}
	ddl, err := os.ReadFile("../db/migrations/000001_users.up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec(string(ddl)).Error; err != nil {
		t.Fatal(err)
	}
	return db
}
