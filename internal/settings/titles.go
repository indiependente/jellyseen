package settings

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/indiependente/jellyseen/internal/store"
)

// Kinds of titles.
const (
	KindMovie  = "movie"
	KindSeries = "series"
)

// Title identifies a movie by its TMDB id or a series by its TVDB id.
type Title struct {
	Kind       string
	ProviderID int
}

// TitleUsers returns the Jellyfin user ids of each title that has its own
// selection. A title that is not in the map uses the default users.
func TitleUsers(ctx context.Context, q *store.Queries) (map[Title][]string, error) {
	rows, err := q.ListTitleUsers(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[Title][]string, len(rows))
	for _, r := range rows {
		var ids []string
		if err := json.Unmarshal([]byte(r.UserIds), &ids); err != nil {
			return nil, fmt.Errorf("users of %s %d: %w", r.Kind, r.ProviderID, err)
		}
		out[Title{Kind: r.Kind, ProviderID: int(r.ProviderID)}] = ids
	}

	return out, nil
}

// SetTitleUsers stores the selection of a title. An empty selection gives the
// title the default users again.
func SetTitleUsers(ctx context.Context, q *store.Queries, t Title, userIDs []string) error {
	if len(userIDs) == 0 {
		return q.DeleteTitleUsers(ctx, store.DeleteTitleUsersParams{Kind: t.Kind, ProviderID: int64(t.ProviderID)})
	}
	raw, err := json.Marshal(userIDs)
	if err != nil {
		return err
	}

	return q.SetTitleUsers(ctx, store.SetTitleUsersParams{Kind: t.Kind, ProviderID: int64(t.ProviderID), UserIds: string(raw)})
}
