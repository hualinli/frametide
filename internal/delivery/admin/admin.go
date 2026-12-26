// Package admin exposes explicit operator actions. No worker polls either dead-letter table.
package admin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"io"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/twmb/franz-go/pkg/kgo"
)

type Sender func(context.Context, *kgo.Record) error

var ErrState = errors.New("missing record or invalid state for this action")

func Run(ctx context.Context, db *pgx.Conn, source, action, id string, send Sender, out io.Writer) error {
	var table string
	switch source {
	case "kafka":
		table = "kafka_dead_letters"
	case "outbox":
		table = "outbox_dead_letters"
	default:
		return errors.New("choose --source kafka or outbox")
	}
	if action == "list" {
		rows, e := db.Query(ctx, "SELECT id::text,status,attempts,replay_count,last_error,failed_at FROM "+table+" ORDER BY failed_at DESC,id LIMIT 100")
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			var key, state, reason string
			var attempts, replays int
			var failed time.Time
			if err := rows.Scan(&key, &state, &attempts, &replays, &reason, &failed); err != nil {
				return err
			}
			if err := json.NewEncoder(out).Encode(map[string]any{"id": key, "status": state, "attempts": attempts, "replays": replays, "reason": reason, "failed_at": failed}); err != nil {
				return err
			}
		}
		return rows.Err()
	}
	if id == "" {
		return errors.New("missing --id")
	}
	var key any
	if source == "outbox" {
		v, e := strconv.ParseInt(id, 10, 64)
		if e != nil {
			return e
		}
		key = v
	} else {
		v, e := uuid.Parse(id)
		if e != nil {
			return e
		}
		key = v
	}
	switch action {
	case "inspect":
		var data string
		if err := db.QueryRow(ctx, "SELECT row_to_json(d)::text FROM "+table+" d WHERE id=$1", key).Scan(&data); err != nil {
			return err
		}
		_, err := fmt.Fprintln(out, data)
		return err
	case "ignore", "reset":
		from, to := "pending", "ignored"
		if action == "reset" {
			if source != "kafka" {
				return ErrState
			}
			from, to = "replaying", "pending"
		}
		tag, err := db.Exec(ctx, "UPDATE "+table+" SET status=$1,updated_at=$2 WHERE id=$3 AND status=$4", to, time.Now().UTC(), key, from)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrState
		}
		_, err = fmt.Fprintln(out, to)
		return err
	case "replay":
		if source == "outbox" {
			// Requeue in one statement, preserving the original identity and timestamp.
			tag, err := db.Exec(ctx, `WITH picked AS (
 UPDATE outbox_dead_letters SET status='requeued',updated_at=$2,replay_count=replay_count+1
 WHERE id=$1 AND status='pending' RETURNING *)
 INSERT INTO outbox_events(id,event_type,aggregate_id,schema_version,payload,created_at,attempts,next_attempt_at)
 SELECT id,event_type,aggregate_id,schema_version,payload,created_at,0,$2 FROM picked`, key, time.Now().UTC())
			if err != nil {
				return err
			}
			if tag.RowsAffected() != 1 {
				return ErrState
			}
			_, err = fmt.Fprintln(out, "requeued")
			return err
		}
		return replayKafka(ctx, db, key, send, out)
	default:
		return errors.New("choose list, inspect, replay, ignore or reset")
	}
}
func replayKafka(ctx context.Context, db *pgx.Conn, id any, send Sender, out io.Writer) error {
	var r kgo.Record
	var raw []byte
	var attempt int
	err := db.QueryRow(ctx, `UPDATE kafka_dead_letters SET status='replaying',updated_at=$2,replay_count=replay_count+1
 WHERE id=$1 AND status='pending' RETURNING topic,partition_id,message_key,payload,headers,replay_count`, id, time.Now().UTC()).Scan(&r.Topic, &r.Partition, &r.Key, &r.Value, &raw, &attempt)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrState
	}
	if err != nil {
		return err
	}
	if err = json.Unmarshal(raw, &r.Headers); err != nil {
		return err
	}
	// An ambiguous broker response must never trigger an automatic resend.
	if err = send(ctx, &r); err != nil {
		return fmt.Errorf("delivery uncertain; inspect before manual reset: %w", err)
	}
	tag, err := db.Exec(ctx, `UPDATE kafka_dead_letters SET status='republished',updated_at=$2
 WHERE id=$1 AND replay_count=$3 AND status='replaying'`, id, time.Now().UTC(), attempt)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrState
	}
	_, err = fmt.Fprintln(out, "republished")
	return err
}
