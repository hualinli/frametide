package verify

import (
	"errors"
	"os"
	"os/exec"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

// The child intentionally exits without running defers or any post-commit hooks.
func TestChild(t *testing.T) {
	mode := os.Getenv("FT_M5_CHILD")
	if mode == "" {
		t.Skip("helper")
	}
	db, err := pgxpool.New(ctx, os.Getenv("FT_M5_DSN"))
	check(err)
	c := redis.NewClient(&redis.Options{Addr: os.Getenv("FT_M5_ADDR"), Password: os.Getenv("FT_M5_PW")})
	f := fixture{db, c}
	p := f.position(true)
	rows := f.next(p, 16)
	if mode == "commit-only" {
		require(t, len(rows) == 1)
		check(f.apply(p, rows, false))
		os.Exit(41)
	}
	if mode == "resume" {
		require(t, len(rows) == 1 && rows[0].Values["liked"] == "0")
		f.gc()
		require(t, c.HLen(ctx, pending).Val() == 1)
		check(f.apply(p, rows, false))
		f.gc()
		return
	}
	t.Fatal(mode)
}

func TestProcessExit(t *testing.T) {
	f := setup(t)
	run := func(mode string) {
		cfg := f.db.Config().ConnConfig
		opts := f.c.Options()
		cmd := exec.Command(os.Args[0], "-test.run=^TestChild$", "-test.timeout=15s")
		cmd.Env = append(os.Environ(), "FT_M5_CHILD="+mode, "FT_M5_DSN="+cfg.ConnString(), "FT_M5_ADDR="+opts.Addr, "FT_M5_PW="+opts.Password)
		out, err := cmd.CombinedOutput()
		if mode == "commit-only" {
			var e *exec.ExitError
			if !errors.As(err, &e) || e.ExitCode() != 41 {
				t.Fatalf("exit: %s", out)
			}
		} else if err != nil {
			t.Fatalf("resume: %s", out)
		}
	}
	a := f.put(2, "1")
	run("commit-only")
	f.state(t, 1, a)
	require(t, f.c.HLen(ctx, pending).Val() == 1)
	b := f.put(2, "0")
	run("resume")
	f.state(t, 0, b)
	require(t, f.c.HLen(ctx, pending).Val() == 0 && f.c.XLen(ctx, stream).Val() == 1)
	t.Log("fresh process resumed after post-commit exit and consumed only the new cancellation")
}

// Exercise lazy counter decrements without changing production follow code.
func TestRoundTrip(t *testing.T) {
	db := database(t)
	for _, file := range []string{"000001_users.up.sql", "000005_social.up.sql"} {
		b, e := os.ReadFile(file)
		check(e)
		execSQL(db, string(b))
	}
	execSQL(db, `INSERT INTO users(id,username,password_hash,created_at) SELECT i,'u'||i,'-',now() FROM generate_series(1,101) i;
 CREATE TABLE counts(target bigint REFERENCES users(id),shard int,n bigint NOT NULL CHECK (n>=0),PRIMARY KEY(target,shard))`)
	change := func(id int, follow bool) {
		tx, err := db.Begin(ctx)
		check(err)
		defer tx.Rollback(ctx)
		_, err = tx.Exec(ctx, "SELECT id FROM users WHERE id=$1 FOR NO KEY UPDATE", id)
		check(err)
		var exists bool
		check(tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM follows WHERE follower_id=$1 AND followee_id=1)", id).Scan(&exists))
		if exists != follow {
			shard := int(mix(uint64(id)) % 64)
			if follow {
				_, err = tx.Exec(ctx, "INSERT INTO follows VALUES($1,1,now())", id)
				check(err)
				_, err = tx.Exec(ctx, "INSERT INTO counts VALUES(1,$1,1) ON CONFLICT(target,shard) DO UPDATE SET n=counts.n+1", shard)
				check(err)
			} else {
				_, err = tx.Exec(ctx, "DELETE FROM follows WHERE follower_id=$1 AND followee_id=1", id)
				check(err)
				tag, e := tx.Exec(ctx, "UPDATE counts SET n=n-1 WHERE target=1 AND shard=$1 AND n>0", shard)
				check(e)
				if tag.RowsAffected() != 1 {
					panic("inconsistent counter")
				}
			}
		}
		check(tx.Commit(ctx))
	}
	for _, on := range []bool{true, false, true} {
		done := make(chan bool, 16)
		for i := 0; i < 16; i++ {
			go func() {
				for j := i; j < 200; j += 16 {
					change(2+j%100, on)
				}
				done <- true
			}()
		}
		for range 16 {
			<-done
		}
		var follows, sum int
		check(db.QueryRow(ctx, "SELECT (SELECT count(*) FROM follows),sum(n) FROM counts").Scan(&follows, &sum))
		require(t, follows == sum && ((on && sum == 100) || (!on && sum == 0)))
	}
	t.Log("16 writers, 100 actors, duplicate follow / unfollow / refollow: 100 -> 0 -> 100")
}
