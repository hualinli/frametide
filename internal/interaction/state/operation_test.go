package state

import (
	"frametide/internal/interaction"
	"github.com/google/uuid"
	"math"
	"testing"
)

func TestOperationScope(t *testing.T) {
	s := State{}
	op := uuid.New()
	k, f, v := s.operation(2, math.MaxInt64, math.MaxInt64, true, op)
	if len(f) != 24 || len(v) != 8 {
		t.Fatal("wrong packed sizes")
	}
	other := op
	other[15] ^= 1
	k2, f2, v2 := s.operation(2, math.MaxInt64, math.MaxInt64, false, other)
	_, f3, v3 := s.operation(2, math.MaxInt64-1, math.MaxInt64-1, true, op)
	if k != k2 || f == f2 || f == f3 || v == v2 || v == v3 {
		t.Fatal("lost operation scope or precision")
	}
	comment, _, _ := (State{Kind: interaction.CommentLikes}).operation(2, math.MaxInt64, math.MaxInt64, true, op)
	if comment == k {
		t.Fatal("shared namespace")
	}
}
