package retention

import (
	"context"
	"errors"
	"fmt"
)

// ErrInfrastructure indicates that a retention run failed preflight
// infrastructure validation before any destructive work was started.
var ErrInfrastructure = errors.New("retention infrastructure preflight failed")

func (s *Service) preflight(ctx context.Context, opts RunOptions) error {
	if opts.DryRun {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.audit != nil {
		if err := s.audit.Preflight(); err != nil {
			return fmt.Errorf("%w: %w", ErrInfrastructure, err)
		}
	}
	return nil
}
