// Package notify sends the result of a job to a Telegram chat.
package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/indiependente/jellyseen/internal/settings"
	"github.com/indiependente/jellyseen/internal/store"
)

// TelegramAPI is the base URL of the Telegram Bot API.
const TelegramAPI = "https://api.telegram.org"

// maxFiles is how many files a message lists. Telegram accepts 4096
// characters in a message.
const maxFiles = 15

// Telegram sends messages with the Telegram Bot API.
type Telegram struct {
	HC   *http.Client
	Base string // TelegramAPI, or a fake in tests
}

// Send posts a text message to a chat. chatID is the id of a chat, a group
// or a channel, or the @name of a public channel.
func (t Telegram) Send(ctx context.Context, token, chatID, text string) error {
	body, err := json.Marshal(map[string]any{"chat_id": chatID, "text": text, "disable_web_page_preview": true})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.Base+"/bot"+token+"/sendMessage", bytes.NewReader(body))
	if err != nil {
		return errors.New("telegram: the bot token is not valid")
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := t.HC.Do(req)
	if err != nil {
		// The URL holds the token: keep only the cause.
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err
		}

		return fmt.Errorf("telegram: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var res struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil || !res.OK {
		switch {
		case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusUnauthorized:
			res.Description = "the bot token is not valid"
		case res.Description == "":
			res.Description = resp.Status
		}

		return fmt.Errorf("telegram: %s", res.Description)
	}

	return nil
}

// File is a file that a job found.
type File struct {
	Title string
	Size  int64
}

// Job is the result of a job.
type Job struct {
	ID       int64
	DryRun   bool   // a scan
	SourceID int64  // the scan that this job applied, or 0
	State    string // done | failed
	Error    string
	Files    []File
}

// Message returns the text for a job, or "" when the job has nothing to tell:
// it finished and found no file.
func Message(j Job) string {
	var total int64
	for _, f := range j.Files {
		total += f.Size
	}
	files := "files"
	if len(j.Files) == 1 {
		files = "file"
	}

	var b strings.Builder
	switch {
	case j.State == "failed":
		fmt.Fprintf(&b, "jellyseen: job #%d failed: %s", j.ID, j.Error)
	case len(j.Files) == 0:
		return ""
	case j.DryRun:
		fmt.Fprintf(&b, "jellyseen: scan #%d found %d %s (%s)", j.ID, len(j.Files), files, gb(total))
	default:
		fmt.Fprintf(&b, "jellyseen: job #%d started the search for %d %s (%s)", j.ID, len(j.Files), files, gb(total))
	}
	for i, f := range j.Files {
		if i == maxFiles {
			fmt.Fprintf(&b, "\nand %d more", len(j.Files)-maxFiles)

			break
		}
		fmt.Fprintf(&b, "\n• %s (%s)", f.Title, gb(f.Size))
	}

	return b.String()
}

func gb(b int64) string { return fmt.Sprintf("%.1f GB", float64(b)/1e9) }

// Jobs sends the result of each job to the Telegram chat in the settings.
type Jobs struct {
	Q        *store.Queries
	Telegram Telegram
}

// JobFinished sends the result of a job. It does nothing when Telegram is not
// set, or when the job has nothing to tell.
func (n Jobs) JobFinished(ctx context.Context, j Job) error {
	v, err := settings.Load(ctx, n.Q)
	if err != nil {
		return err
	}
	text := Message(j)
	if !v.TelegramOn() || text == "" {
		return nil
	}

	return n.Telegram.Send(ctx, v.TelegramToken, v.TelegramChatID, text)
}
