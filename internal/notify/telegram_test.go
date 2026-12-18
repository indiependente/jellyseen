package notify

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/indiependente/jellyseen/internal/settings"
	"github.com/indiependente/jellyseen/internal/store"
)

type sent struct {
	Path   string
	ChatID string `json:"chat_id"`
	Text   string `json:"text"`
}

// fakeTelegram accepts the token "good" and the chat "-100" and records the
// messages.
func fakeTelegram(t *testing.T) (Telegram, *[]sent) {
	t.Helper()
	var got []sent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m := sent{Path: r.URL.Path}
		_ = json.NewDecoder(r.Body).Decode(&m)
		switch {
		case r.URL.Path != "/botgood/sendMessage":
			// Telegram answers a token that it does not know with 404.
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"ok":false,"error_code":404,"description":"Not Found"}`))
		case m.ChatID != "-100":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"ok":false,"description":"Bad Request: chat not found"}`))
		default:
			got = append(got, m)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	}))
	t.Cleanup(srv.Close)

	return Telegram{HC: srv.Client(), Base: srv.URL}, &got
}

func TestSend(t *testing.T) {
	tg, got := fakeTelegram(t)

	if err := tg.Send(t.Context(), "good", "-100", "hello"); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 1 || (*got)[0].Text != "hello" {
		t.Fatalf("sent %+v", *got)
	}

	err := tg.Send(t.Context(), "good", "-1", "hello")
	if err == nil || !strings.Contains(err.Error(), "chat not found") {
		t.Fatalf("wrong chat: %v", err)
	}
	if err := tg.Send(t.Context(), "bad", "-100", "hello"); err == nil || !strings.Contains(err.Error(), "bot token is not valid") {
		t.Fatalf("wrong token: %v", err)
	}
}

func TestSendErrorNeverShowsTheToken(t *testing.T) {
	// The token is in the URL, and a network error names the URL.
	tg := Telegram{HC: http.DefaultClient, Base: "http://127.0.0.1:1"}

	err := tg.Send(t.Context(), "SECRET-TOKEN", "-100", "hello")
	if err == nil || strings.Contains(err.Error(), "SECRET-TOKEN") {
		t.Fatalf("error = %v", err)
	}
}

func TestMessage(t *testing.T) {
	files := []File{{Title: "Arrival", Size: 20e9}, {Title: "BB S01E01", Size: 5e9}}
	tests := map[string]struct {
		job  Job
		want string // "" means no message
	}{
		"scan with files": {
			Job{ID: 7, DryRun: true, State: "done", Files: files},
			"jellyseen: scan #7 found 2 files (25.0 GB)\n• Arrival (20.0 GB)\n• BB S01E01 (5.0 GB)",
		},
		"search of a scan": {
			Job{ID: 8, SourceID: 7, State: "done", Files: files[:1]},
			"jellyseen: job #8 started the search for 1 file (20.0 GB)\n• Arrival (20.0 GB)",
		},
		"scheduled": {
			Job{ID: 9, State: "done", Files: files[:1]},
			"jellyseen: job #9 started the search for 1 file (20.0 GB)\n• Arrival (20.0 GB)",
		},
		"failed": {
			Job{ID: 10, State: "failed", Error: "sonarr: 500", Files: files[:1]},
			"jellyseen: job #10 failed: sonarr: 500\n• Arrival (20.0 GB)",
		},
		"nothing found": {Job{ID: 11, State: "done"}, ""},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			if got := Message(tc.job); got != tc.want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, tc.want)
			}
		})
	}
}

func TestMessageKeepsALongListShort(t *testing.T) {
	j := Job{ID: 1, DryRun: true, State: "done"}
	for range 40 {
		j.Files = append(j.Files, File{Title: "Movie", Size: 1e9})
	}
	got := Message(j)
	if strings.Count(got, "•") != maxFiles || !strings.HasSuffix(got, "and 25 more") {
		t.Fatalf("got:\n%s", got)
	}
}

func TestJobFinished(t *testing.T) {
	tg, got := fakeTelegram(t)
	conn, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	q := store.New(conn)
	n := Jobs{Q: q, Telegram: tg}
	job := Job{ID: 7, DryRun: true, State: "done", Files: []File{{Title: "Arrival", Size: 20e9}}}

	// No Telegram settings: nothing is sent, and it is not an error.
	if err := n.JobFinished(t.Context(), job); err != nil || len(*got) != 0 {
		t.Fatalf("with no settings: %v, sent %+v", err, *got)
	}

	v := settings.Defaults()
	v.TelegramToken, v.TelegramChatID = "good", "-100"
	if err := settings.Save(t.Context(), q, v); err != nil {
		t.Fatal(err)
	}
	if err := n.JobFinished(t.Context(), job); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 1 || !strings.Contains((*got)[0].Text, "scan #7 found 1 file") {
		t.Fatalf("sent %+v", *got)
	}

	// A job that found nothing sends nothing.
	if err := n.JobFinished(t.Context(), Job{ID: 8, State: "done"}); err != nil || len(*got) != 1 {
		t.Fatalf("empty job: %v, sent %+v", err, *got)
	}
}
