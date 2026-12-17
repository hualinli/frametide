package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"time"

	"github.com/redis/go-redis/v9"

	"frametide/internal/apperr"
)

var ErrInvalidSession = apperr.InvalidSession

type Sessions struct {
	client *redis.Client
	idle   time.Duration
	maxAge time.Duration
}

func NewSessions(client *redis.Client, idle, maxAge time.Duration) *Sessions {
	return &Sessions{client: client, idle: idle, maxAge: maxAge}
}

const tokenBytes = 32

func sessionKey(token string) string {
	sum := sha256.Sum256([]byte(token))
	return "frametide:session:" + hex.EncodeToString(sum[:])
}

func validToken(token string) bool {
	if len(token) != base64.RawURLEncoding.EncodedLen(tokenBytes) {
		return false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(token)
	return err == nil && len(raw) == tokenBytes
}

// Redis supplies the clock for both deadlines, even across different API instances.
const sessionClock = `
local t = redis.call('TIME')
local now = t[1] * 1000 + math.floor(t[2] / 1000)
`

var createSession = redis.NewScript(sessionClock + `
local absolute = now + tonumber(ARGV[3])
local expires = math.min(now + tonumber(ARGV[2]), absolute)
return redis.call('SET', KEYS[1], ARGV[1] .. ':' .. absolute, 'PXAT', expires, 'NX')
`)

func (s *Sessions) Create(ctx context.Context, userID int64) (string, error) {
	if userID <= 0 || s.idle < time.Millisecond || s.maxAge < time.Millisecond {
		return "", errors.New("invalid session user or lifetime")
	}
	var raw [tokenBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw[:])
	err := createSession.Run(ctx, s.client, []string{sessionKey(token)},
		userID, s.idle.Milliseconds(), s.maxAge.Milliseconds()).Err()
	if err != nil {
		return "", err
	}
	return token, nil
}

// Keep the Snowflake ID as text through Lua. Only timestamps fit safely in a double.
// Checking and extending the existing key atomically prevents a logout race.
var resolveSession = redis.NewScript(sessionClock + `
local value = redis.call('GET', KEYS[1])
if not value or redis.call('PTTL', KEYS[1]) <= 0 then return false end
local uid, absolute = string.match(value, '^(%d+):(%d+)$')
if not uid then return redis.error_reply('corrupt session') end
local expires = math.min(now + tonumber(ARGV[1]), tonumber(absolute))
if expires <= now then return false end
redis.call('PEXPIREAT', KEYS[1], expires)
return uid
`)

func (s *Sessions) Resolve(ctx context.Context, token string) (int64, error) {
	if !validToken(token) {
		return 0, ErrInvalidSession
	}
	id, err := resolveSession.Run(ctx, s.client, []string{sessionKey(token)}, s.idle.Milliseconds()).Int64()
	if errors.Is(err, redis.Nil) {
		return 0, ErrInvalidSession
	}
	return id, err
}

func (s *Sessions) Revoke(ctx context.Context, token string) error {
	if !validToken(token) {
		return nil
	}
	return s.client.Del(ctx, sessionKey(token)).Err()
}
