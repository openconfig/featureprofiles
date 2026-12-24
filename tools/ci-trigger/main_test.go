// Copyright 2026 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/google/go-github/v50/github"
)

func signedWebhookRequest(t *testing.T, eventType, body, secret string) *http.Request {
	t.Helper()
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-GitHub-Event", eventType)
	req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	return req
}

func TestWebhookWorkerPoolAndBackpressure(t *testing.T) {
	const secret = "test-webhook-secret"
	t.Setenv("GITHUB_WEBHOOK_SECRET", secret)

	synctest.Test(t, func(t *testing.T) {
		const capacity = maxEventWorkers + maxEventQueueSize
		queue := make(chan any, maxEventQueueSize)
		release := make(chan struct{})
		var inFlight atomic.Int32
		var processed [capacity]atomic.Int32
		for range maxEventWorkers {
			go runEventWorker(queue, func(event any) {
				if got := inFlight.Add(1); got > maxEventWorkers {
					t.Errorf("concurrent workers = %d, want <= %d", got, maxEventWorkers)
				}
				defer inFlight.Add(-1)
				<-release
				pr, ok := event.(*github.PullRequestEvent)
				if !ok || pr.GetNumber() < 1 || pr.GetNumber() > capacity {
					t.Errorf("unexpected event: %v", event)
					return
				}
				processed[pr.GetNumber()-1].Add(1)
			})
		}

		handler := newWebhookHandler(queue)
		checkStatus := func(eventType, body string, want int) {
			t.Helper()
			rr := httptest.NewRecorder()
			handler(rr, signedWebhookRequest(t, eventType, body, secret))
			if rr.Code != want {
				t.Errorf("%s %s: got status %d, want %d", eventType, body, rr.Code, want)
			}
		}
		checkPR := func(number, want int) {
			t.Helper()
			checkStatus("pull_request", fmt.Sprintf(`{"action":"synchronize","number":%d}`, number), want)
		}
		checkComment := func(login, body string, want int) {
			t.Helper()
			checkStatus("issue_comment", fmt.Sprintf(`{
				"action":"created",
				"issue":{"number":1,"pull_request":{"url":"https://api.github.com/repos/o/r/pulls/1"}},
				"comment":{"user":{"login":%q},"body":%q}
			}`, login, body), want)
		}

		// Wait until all workers are blocked on release before filling the queue.
		for i := 1; i <= maxEventWorkers; i++ {
			checkPR(i, http.StatusOK)
		}
		synctest.Wait()
		if got := inFlight.Load(); got != maxEventWorkers {
			t.Errorf("active workers = %d, want %d", got, maxEventWorkers)
		}

		// PR chatter must leave the entire queue available for real triggers.
		checkComment("reviewer", "Looks good!", http.StatusOK)
		checkComment(githubBotName, "Report for /fptest all", http.StatusOK)
		if got := len(queue); got != 0 {
			t.Errorf("queued events after ignored comments = %d, want 0", got)
		}
		for i := maxEventWorkers + 1; i <= capacity; i++ {
			checkPR(i, http.StatusOK)
		}
		if got := len(queue); got != maxEventQueueSize {
			t.Errorf("queued events = %d, want %d", got, maxEventQueueSize)
		}

		// Ignored events don't need a queue slot, even when the queue is full.
		checkStatus("pull_request", `{"action":"labeled","number":1}`, http.StatusOK)
		checkStatus("issue_comment", `{"action":"created","issue":{"number":1}}`, http.StatusOK)
		checkComment("reviewer", "Looks good!", http.StatusOK)
		checkComment(githubBotName, "Report for /fptest all", http.StatusOK)
		checkComment("reviewer", "/fptest all", http.StatusServiceUnavailable)
		for i := 1; i <= 5; i++ {
			checkPR(capacity+i, http.StatusServiceUnavailable)
		}

		close(release)
		close(queue)
		synctest.Wait()
		for i := range processed {
			if got := processed[i].Load(); got != 1 {
				t.Errorf("PR %d processed %d times, want once", i+1, got)
			}
		}
	})
}

func TestWebhookHandlerErrors(t *testing.T) {
	const secret = "test-webhook-secret"
	const validBody = `{"action":"synchronize","number":1}`
	t.Setenv("GITHUB_WEBHOOK_SECRET", secret)

	tests := []struct {
		name          string
		body          string
		signingSecret string
		fetchSecret   func() ([]byte, error)
		wantStatus    int
	}{
		{
			name:          "invalid signature",
			body:          validBody,
			signingSecret: "wrong-secret",
			fetchSecret:   fetchWebhookSecret,
			wantStatus:    http.StatusBadRequest,
		},
		{
			name:          "malformed signed JSON",
			body:          `{"action":"synchronize",`,
			signingSecret: secret,
			fetchSecret:   fetchWebhookSecret,
			wantStatus:    http.StatusBadRequest,
		},
		{
			name:          "secret lookup failed",
			body:          validBody,
			signingSecret: secret,
			fetchSecret:   func() ([]byte, error) { return nil, errors.New("secret lookup failed") },
			wantStatus:    http.StatusInternalServerError,
		},
		{
			name:          "empty secret",
			body:          validBody,
			signingSecret: secret,
			fetchSecret:   func() ([]byte, error) { return []byte{}, nil },
			wantStatus:    http.StatusInternalServerError,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			queue := make(chan any, 1)
			handler := newWebhookHandlerWithSecret(queue, tc.fetchSecret)
			rr := httptest.NewRecorder()
			handler(rr, signedWebhookRequest(t, "pull_request", tc.body, tc.signingSecret))
			if rr.Code != tc.wantStatus {
				t.Errorf("status = %d, want %d", rr.Code, tc.wantStatus)
			}
			if got := len(queue); got != 0 {
				t.Errorf("queued events = %d, want 0", got)
			}
		})
	}
}

func TestShouldProcessEvent(t *testing.T) {
	prIssue := &github.Issue{
		PullRequestLinks: &github.PullRequestLinks{URL: github.String("https://api.github.com/repos/o/r/pulls/1")},
	}
	comment := func(issue *github.Issue, action, login, body string) *github.IssueCommentEvent {
		return &github.IssueCommentEvent{
			Action: github.String(action),
			Issue:  issue,
			Comment: &github.IssueComment{
				User: &github.User{Login: github.String(login)},
				Body: github.String(body),
			},
		}
	}
	tests := []struct {
		name  string
		event any
		want  bool
	}{
		{
			name:  "PR opened",
			event: &github.PullRequestEvent{Action: github.String("opened")},
			want:  true,
		},
		{
			name:  "PR synchronize",
			event: &github.PullRequestEvent{Action: github.String("synchronize")},
			want:  true,
		},
		{
			name:  "PR labeled ignored",
			event: &github.PullRequestEvent{Action: github.String("labeled")},
			want:  false,
		},
		{
			name:  "PR trigger command",
			event: comment(prIssue, "created", "reviewer", "Please run /FPTest Cisco-XRd again"),
			want:  true,
		},
		{
			name:  "ordinary PR reply ignored",
			event: comment(prIssue, "created", "reviewer", "Looks good!"),
			want:  false,
		},
		{
			name:  "unknown trigger ignored",
			event: comment(prIssue, "created", "reviewer", "/fptest unknown"),
			want:  false,
		},
		{
			name:  "bot report mentioning a trigger ignored",
			event: comment(prIssue, "created", githubBotName, "Report for /fptest all"),
			want:  false,
		},
		{
			name:  "PR issue comment edited ignored",
			event: comment(prIssue, "edited", "reviewer", "/fptest all"),
			want:  false,
		},
		{
			name:  "non-PR issue comment ignored",
			event: comment(&github.Issue{}, "created", "reviewer", "/fptest all"),
			want:  false,
		},
		{
			name:  "unknown event ignored",
			event: &github.PingEvent{},
			want:  false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldProcessEvent(tc.event); got != tc.want {
				t.Errorf("shouldProcessEvent() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRunEventWorkerRecoversPanic(t *testing.T) {
	queue := make(chan any, 2)
	queue <- "panic"
	queue <- "ok"
	close(queue)

	var okProcessed bool
	runEventWorker(queue, func(event any) {
		if event == "panic" {
			panic("boom")
		}
		okProcessed = true
	})
	if !okProcessed {
		t.Error("worker did not continue processing after panic")
	}
}
