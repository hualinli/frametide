package state

import (
	"context"
	"encoding/binary"
	"errors"
	"strconv"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// Changing the modulus moves live IDs. Keep it stable throughout the deduplication window.
const operationBuckets = 2048

func (s State) operation(part int, actor, target int64, on bool, op uuid.UUID) (key, field, fingerprint string) {
	bucket := binary.BigEndian.Uint64(op[:8]) % operationBuckets
	key = s.prefix(part) + "ops:" + strconv.FormatUint(bucket, 10)
	var f [24]byte
	binary.BigEndian.PutUint64(f[:8], uint64(actor))
	copy(f[8:], op[:])
	// Positive Snowflakes use 63 bits. Never round-trip these IDs through Lua numbers.
	v := uint64(target) << 1
	if on {
		v |= 1
	}
	var intent [8]byte
	binary.BigEndian.PutUint64(intent[:], v)
	return key, string(f[:]), string(intent[:])
}

// Fail before accepting mutations on older servers. A Lua runtime error after
// XADD would otherwise leave earlier writes in place.
func CheckOperationSupport(ctx context.Context, client *redis.Client) error {
	info, err := client.Do(ctx, "COMMAND", "INFO", "HSETEX").Slice()
	if err != nil {
		return err
	}
	if len(info) != 1 || info[0] == nil {
		return errors.New("Redis State requires HSETEX")
	}
	return nil
}
