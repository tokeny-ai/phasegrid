package approval

import (
	"context"

	"github.com/tokeny-ai/phasegrid/internal/platform/db"
)

// WithApprovedExecution lets external tests replay the executor's marker to prove a request runs only once.
func WithApprovedExecution(ctx context.Context, requestID string) context.Context {
	return withApprovedExecution(ctx, requestID)
}

// SetBeforeStateWrite installs the hook decide/delegate/cancel run just before their guarded UPDATEs, so tests
// can emulate a concurrent decision committing between the read and the write; nil removes it.
func SetBeforeStateWrite(s *Service, fn func(ctx context.Context, tx db.Tx)) {
	s.beforeStateWrite = fn
}
