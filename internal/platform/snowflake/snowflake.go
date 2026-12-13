// Package snowflake generates 63-bit IDs using milliseconds, a node and a sequence.
package snowflake

import (
	"errors"
	"sync"
	"time"
)

const (
	epochMS      int64 = 1_767_225_600_000 // 2026-01-01 00:00:00 UTC
	timeBits           = 41
	nodeBits           = 10
	sequenceBits       = 12
)

// Generator is safe for concurrent use. Each active generator needs a unique node ID.
type Generator struct {
	mu       sync.Mutex
	nodeID   int64
	lastMS   int64
	sequence int64
	now      func() time.Time
}

func New(nodeID int64) (*Generator, error) {
	if nodeID < 0 || nodeID >= 1<<nodeBits {
		return nil, errors.New("snowflake: node ID must be between 0 and 1023")
	}
	return &Generator{nodeID: nodeID, lastMS: -1, now: time.Now}, nil
}

// Next waits for the next millisecond if the sequence is full.
// A clock rollback fails without resetting the previous timestamp or sequence.
func (g *Generator) Next() (int64, error) {
	g.mu.Lock()
	defer g.mu.Unlock()

	for {
		ms := g.now().UnixMilli() - epochMS
		switch {
		case ms < 0 || ms >= 1<<timeBits:
			return 0, errors.New("snowflake: timestamp out of range")
		case ms < g.lastMS:
			return 0, errors.New("snowflake: clock moved backwards")
		case ms > g.lastMS:
			g.lastMS, g.sequence = ms, 0
		case g.sequence == (1<<sequenceBits)-1:
			time.Sleep(time.Millisecond)
			continue
		default:
			g.sequence++
		}

		return ms<<(nodeBits+sequenceBits) | g.nodeID<<sequenceBits | g.sequence, nil
	}
}
