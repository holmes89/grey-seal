//go:build live

package task_test

// Live check against a real LiteLLM gateway and model. Not part of
// `make test`; run it by hand:
//
//	curl -s -X POST -H 'Content-Type: application/json' -d '{"count":40}' \
//	  http://<lynx-api>:9000/schemas.lynx.services.v1.FeedService/ListArticles > /tmp/articles.json
//	TASK_LIVE_LITELLM_URL=http://<litellm>:4000 TASK_LIVE_ARTICLES=/tmp/articles.json \
//	  go test -tags live -run TestLive -v -timeout 30m ./lib/greyseal/task/
//
// TASK_LIVE_LITELLM_KEY is sent as the bearer token when set. The articles
// file is read at run time so no feed text is committed.

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/holmes89/grey-seal/lib/greyseal/task"
	"github.com/holmes89/grey-seal/lib/repo/litellm"
	"go.uber.org/zap"
)

type liveArticle struct {
	ID          string `json:"id"`
	FeedUUID    string `json:"feedUuid"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	Description string `json:"description"`
}

var (
	tagRE   = regexp.MustCompile(`(?s)<[^>]*>`)
	spaceRE = regexp.MustCompile(`\s+`)
	linkRE  = regexp.MustCompile(`https?://\S+`)
)

func plainText(s string) string {
	s = html.UnescapeString(tagRE.ReplaceAllString(s, " "))
	s = linkRE.ReplaceAllString(s, "")
	return strings.TrimSpace(spaceRE.ReplaceAllString(s, " "))
}

func liveSetup(t *testing.T) (*litellm.Client, []liveArticle) {
	url, path := os.Getenv("TASK_LIVE_LITELLM_URL"), os.Getenv("TASK_LIVE_ARTICLES")
	if url == "" || path == "" {
		t.Skip("TASK_LIVE_LITELLM_URL and TASK_LIVE_ARTICLES are required")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Articles []liveArticle `json:"articles"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	var usable []liveArticle
	seen := map[string]bool{}
	for _, a := range resp.Articles {
		a.Description = plainText(a.Description)
		key := strings.ToLower(a.Title)
		// Skip link-only items (an HN entry is mostly URLs and counts) and
		// repeats of the same story.
		if len(a.Description) < 200 || seen[key] {
			continue
		}
		seen[key] = true
		usable = append(usable, a)
	}
	if len(usable) < 5 {
		t.Fatalf("need at least 5 articles with text, got %d", len(usable))
	}
	return litellm.NewClient(url, os.Getenv("TASK_LIVE_LITELLM_KEY"), nil), usable
}

func runLive(t *testing.T, svc task.Service, req task.Request) (string, *task.Complete, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()
	var result string
	var done *task.Complete
	err := svc.RunTask(ctx, req, func(e task.Event) error {
		switch {
		case e.Progress != nil:
			t.Logf("  progress: %s (attempt %d) %s", e.Progress.Stage, e.Progress.Attempt, e.Progress.Message)
		case e.Complete != nil:
			done = e.Complete
		default:
			result = e.ResultJSON
		}
		return nil
	})
	return result, done, err
}

func TestLiveCandidateSummary(t *testing.T) {
	client, articles := liveSetup(t)
	roles, err := task.LoadRoles("")
	if err != nil {
		t.Fatal(err)
	}
	svc := task.NewTaskService(roles, client, zap.NewNop())
	for _, a := range articles[:3] {
		words := strings.Fields(a.Description)
		if len(words) > 1500 {
			words = words[:1500]
		}
		result, done, err := runLive(t, svc, task.Request{
			Role: "sealion.candidate.summary", Caller: "sealion",
			Input:          a.Title + "\n\n" + strings.Join(words, " "),
			IdempotencyKey: "candidate:" + a.ID,
		})
		if err != nil {
			t.Errorf("summary for %q: %v", a.Title, err)
			continue
		}
		t.Logf("%q -> %s (%d+%d tokens, %s, %d attempt(s))", a.Title, result, done.PromptTokens, done.CompletionTokens, done.Duration.Round(time.Millisecond), done.Attempts)
	}
}

func TestLiveBriefingCompose(t *testing.T) {
	client, articles := liveSetup(t)
	roles, err := task.LoadRoles("")
	if err != nil {
		t.Fatal(err)
	}
	svc := task.NewTaskService(roles, client, zap.NewNop())

	// A packet in the shape design-sea-lion's assembly job builds: thread
	// labels and notes, then each item's id, title, source, summary and
	// deterministic reason. The threads are samples; the items are real.
	type item struct {
		ID, Title, Source, Summary, Reason string
	}
	threads := []struct{ Label, Note string }{
		{"Small models that do real work", "Getting 1B to 9B local models to do useful, checkable work through one gateway."},
		{"What programming becomes", "Notes toward an essay on how the craft changes when agents write most code."},
	}
	var items []item
	ids := map[string]bool{}
	for i, a := range articles[:5] {
		summary := a.Description
		if len(summary) > 300 {
			summary = summary[:300]
		}
		reason := fmt.Sprintf("Close to the thread %q (similarity 0.%d).", threads[i%2].Label, 61-i*3)
		if i == 4 {
			reason = "Wildcard: from a feed category you have seen least this fortnight."
		}
		items = append(items, item{ID: "cand-" + a.ID, Title: a.Title, Source: a.URL, Summary: summary, Reason: reason})
		ids["cand-"+a.ID] = true
	}
	packet, _ := json.MarshalIndent(map[string]any{"threads": threads, "items": items}, "", "  ")

	result, done, err := runLive(t, svc, task.Request{
		Role: "andre.briefing.compose", Caller: "sealion",
		Input:          "Briefing packet:\n" + string(packet),
		IdempotencyKey: "briefing:live-check",
	})
	if err != nil {
		t.Fatalf("briefing: %v", err)
	}
	t.Logf("briefing -> %s", result)
	t.Logf("%d+%d tokens, %s, %d attempt(s)", done.PromptTokens, done.CompletionTokens, done.Duration.Round(time.Millisecond), done.Attempts)

	// R1 is sea-lion's check (ids must come from the packet); report it here
	// so the live run shows how often the small model would trip it.
	var out struct {
		Items []struct{ ID string } `json:"items"`
	}
	if err := json.Unmarshal([]byte(result), &out); err != nil {
		t.Fatal(err)
	}
	unknown := 0
	for _, it := range out.Items {
		if !ids[it.ID] {
			unknown++
		}
	}
	t.Logf("items: %d, ids not in the packet (sea-lion would drop them): %d", len(out.Items), unknown)
}

func TestLiveModelFailureIsAnError(t *testing.T) {
	client, _ := liveSetup(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "missing.yaml"), []byte("slug: live.missing\nmodel_alias: andre-missing\nsystem: x\nmax_attempts: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	roles, err := task.LoadRoles(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc := task.NewTaskService(roles, client, zap.NewNop())
	_, _, err = runLive(t, svc, task.Request{Role: "live.missing", Input: "x", OutputSchema: `{"type":"object"}`})
	if err == nil {
		t.Fatal("want an error for an alias the gateway does not have")
	}
	if !strings.Contains(err.Error(), task.ErrModel.Error()) {
		t.Fatalf("want ErrModel, got %v", err)
	}
	t.Logf("unknown alias -> %v", err)
}
