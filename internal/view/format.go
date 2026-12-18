package view

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/indiependente/jellyseen/internal/jellyfin"
	"github.com/indiependente/jellyseen/internal/settings"
	"github.com/indiependente/jellyseen/internal/store"
)

// GB formats a size in bytes as gigabytes.
func GB(b int64) string {
	return fmt.Sprintf("%.1f GB", float64(b)/1e9)
}

// Hours formats a duration in hours, for the schedule field.
func Hours(d time.Duration) string {
	return strconv.FormatFloat(d.Hours(), 'f', -1, 64)
}

// Float formats a number for a form field.
func Float(f float64) string {
	return strconv.FormatFloat(f, 'f', -1, 64)
}

// keyHint is the placeholder of an API key field.
func keyHint(stored string) string {
	if stored != "" {
		return "stored, type to replace"
	}

	return ""
}

var kindLabels = map[string]string{settings.KindMovie: "Movie", settings.KindSeries: "Series"}

// userNames lists the names of the users with the given ids.
func userNames(users []jellyfin.User, ids []string) string {
	var names []string
	for _, u := range users {
		if slices.Contains(ids, u.ID) {
			names = append(names, u.Name)
		}
	}

	return strings.Join(names, ", ")
}

// Ago formats a unix time relative to now.
func Ago(unix int64) string {
	if unix == 0 {
		return ""
	}
	d := time.Since(time.Unix(unix, 0)).Round(time.Minute)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}

	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

// Took formats how long a job ran.
func Took(start, end int64) string {
	if start == 0 || end == 0 {
		return ""
	}

	return (time.Duration(end-start) * time.Second).String()
}

func count(n int64) string { return strconv.FormatInt(n, 10) }

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}

	return many
}

func total(items []store.ListJobItemsRow) int64 {
	var sum int64
	for _, it := range items {
		sum += it.OldSize
	}

	return sum
}

var labels = map[string]string{
	// files
	"searching":  "Searching",
	"done":       "Replaced",
	"no_release": "No release",
	"candidate":  "Candidate",
	// jobs
	"queued":  "Queued",
	"running": "Running",
	"failed":  "Failed",
}

var badges = map[string]string{
	"searching":  "badge-warning",
	"done":       "badge-success",
	"no_release": "badge-ghost",
	"candidate":  "badge-info",
	"queued":     "badge-ghost",
	"running":    "badge-warning",
	"failed":     "badge-error",
}

// jobLabel names a job state. A finished job reads better as "Done" than as
// "Replaced".
func jobLabel(state string) string {
	if state == "done" {
		return "Done"
	}

	return labels[state]
}
