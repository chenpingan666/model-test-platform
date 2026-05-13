package adapters

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"model-test-platform/server/internal/domain"
)

func TestGenericAsyncMediaCreatePollAndDownload(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/tasks":
			if r.Method != http.MethodPost {
				t.Fatalf("create method = %s", r.Method)
			}
			_, _ = fmt.Fprint(w, `{"data":{"id":"task-1","status":"processing"}}`)
		case "/v1/tasks/task-1":
			_, _ = fmt.Fprintf(w, `{"data":{"status":"succeeded","artifacts":[{"url":"%s/artifacts/task-1.png"}]}}`, serverURL(r))
		case "/artifacts/task-1.png":
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write([]byte("png-bytes"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	adapter := NewGenericAsyncMediaAdapter(server.Client())
	config := ProviderConfig{
		BaseURL: server.URL + "/v1",
		APIKey:  "sk-media",
		Metadata: map[string]any{
			"create_path":        "/tasks",
			"poll_path":          "/tasks/{task_id}",
			"task_id_path":       "data.id",
			"status_path":        "data.status",
			"artifact_urls_path": "data.artifacts[*].url",
			"poll_interval_ms":   float64(1000),
			"deadline_ms":        float64(120000),
		},
	}
	createBefore := time.Now()
	created, err := adapter.CreateTask(context.Background(), InvokeRequest{
		Config:      config,
		Model:       "video-test",
		Capability:  domain.CapabilityVideo,
		RequestBody: map[string]any{"prompt": "ping"},
	})
	createAfter := time.Now()
	if err != nil {
		t.Fatalf("CreateTask() error = %v", err)
	}
	if created.UpstreamTaskID != "task-1" {
		t.Fatalf("created = %#v", created)
	}
	assertTimeBetween(t, "created.NextPollAt", created.NextPollAt, createBefore.Add(time.Second), createAfter.Add(time.Second))
	assertTimeBetween(t, "created.DeadlineAt", created.DeadlineAt, createBefore.Add(120*time.Second), createAfter.Add(120*time.Second))
	pollBefore := time.Now()
	polled, err := adapter.PollTask(context.Background(), TaskPollRequest{Config: config, UpstreamTaskID: "task-1"})
	pollAfter := time.Now()
	if err != nil {
		t.Fatalf("PollTask() error = %v", err)
	}
	if polled.NextPollAt == nil {
		t.Fatalf("polled.NextPollAt is nil")
	}
	assertTimeBetween(t, "polled.NextPollAt", *polled.NextPollAt, pollBefore.Add(time.Second), pollAfter.Add(time.Second))
	urls, _ := polled.Metadata["artifact_urls"].([]string)
	if polled.Status != "succeeded" || len(urls) != 1 {
		t.Fatalf("polled = %#v", polled)
	}
	artifacts, err := adapter.DownloadArtifacts(context.Background(), ArtifactRequest{Config: config, Metadata: polled.Metadata})
	if err != nil {
		t.Fatalf("DownloadArtifacts() error = %v", err)
	}
	if len(artifacts) != 1 || artifacts[0].Kind != domain.ArtifactImage {
		t.Fatalf("artifacts = %#v", artifacts)
	}
	defer artifacts[0].Body.Close()
	body, _ := io.ReadAll(artifacts[0].Body)
	if string(body) != "png-bytes" {
		t.Fatalf("artifact body = %q", body)
	}
}

func TestGenericAsyncMediaDownloadEmbeddedBase64Artifact(t *testing.T) {
	adapter := NewGenericAsyncMediaAdapter(nil)
	payload := "data:audio/wav;base64," + base64.StdEncoding.EncodeToString([]byte("wav-bytes"))
	artifacts, err := adapter.DownloadArtifacts(context.Background(), ArtifactRequest{
		Metadata: map[string]any{"artifact_urls": []string{payload}},
	})
	if err != nil {
		t.Fatalf("DownloadArtifacts() error = %v", err)
	}
	if len(artifacts) != 1 || artifacts[0].Kind != domain.ArtifactAudio || artifacts[0].MimeType != "audio/wav" {
		t.Fatalf("artifacts = %#v, want audio wav", artifacts)
	}
	defer artifacts[0].Body.Close()
	body, _ := io.ReadAll(artifacts[0].Body)
	if string(body) != "wav-bytes" {
		t.Fatalf("artifact body = %q", body)
	}
}

func serverURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

func assertTimeBetween(t *testing.T, name string, got, wantStart, wantEnd time.Time) {
	t.Helper()
	if got.Before(wantStart) || got.After(wantEnd) {
		t.Fatalf("%s = %s, want between %s and %s", name, got, wantStart, wantEnd)
	}
}
