package requests

import (
	"context"
	"fmt"

	"github.com/manuwazhere/eminenza/internal/scoring"
)

// profileNow is the profile with the size limits of now (MAX_BITRATE): what a
// search, the comparison of what there is and the choice of a pack rank with.
// Without a value it is Profile itself, not a copy worked out again; nil
// without a profile. The lists already saved keep what the search wrote.
func (s *Service) profileNow(ctx context.Context) (*scoring.Profile, error) {
	if s.Profile == nil || s.MaxBitrate == nil {
		return s.Profile, nil
	}
	mbit, set, err := s.MaxBitrate(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the maximum bitrate: %w", err)
	}
	if !set {
		return s.Profile, nil
	}
	return s.Profile.WithMaxBitrate(mbit), nil
}
