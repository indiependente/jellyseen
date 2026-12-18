package view

import (
	"fmt"
	"time"
)

// GB formats a size in bytes as gigabytes.
func GB(b int64) string {
	return fmt.Sprintf("%.1f GB", float64(b)/1e9)
}

// Ago formats a unix time relative to now.
func Ago(unix int64) string {
	if unix == 0 {
		return "never"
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

var stateLabels = map[string]string{
	"candidate":  "Candidate",
	"searching":  "Searching",
	"done":       "Replaced",
	"no_release": "No release",
}

var stateBadges = map[string]string{
	"candidate":  "badge-info",
	"searching":  "badge-warning",
	"done":       "badge-success",
	"no_release": "badge-ghost",
}
