package delivery

import (
	"context"

	"readyrec/internal/studio/core"
)

// HasLiveService checks effective routing before moving a project to the
// recycle bin. A release record may still say active after it has expired,
// been withdrawn, or been replaced by a newer generation of the same scene.
func HasLiveService(ctx context.Context, store *core.Store, project string) (bool, error) {
	s, err := (&service{store: store}).load(ctx, project)
	if err != nil {
		return false, err
	}
	for _, release := range s.releases {
		if release.Online && release.State == "active" {
			return true, nil
		}
	}
	return false, nil
}
