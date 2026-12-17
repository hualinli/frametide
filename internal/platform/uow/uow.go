// Package uow defines application transaction boundaries without an ORM dependency.
package uow

import "context"

// UnitOfWork provides transaction-bound repositories for the duration of fn.
// Implementations may retry fn. Keep external side effects outside the callback.
type UnitOfWork[T any] interface {
	WithinTx(ctx context.Context, fn func(T) error) error
}
