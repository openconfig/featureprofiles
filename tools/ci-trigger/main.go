// Copyright 2023 Google LLC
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

// ci-trigger is a Google Cloud Run container that manages FeatureProfiles CI
// events.  The Cloud Run container uses the GitHub API to inspect pull requests
// and identify changes.  If a pull request changes Ondatra tests, an authorized
// user can comment in the pull request to cause CI Trigger to launch a Google
// Cloud Build task to validate tests on various virtual/hardware platforms.
package main

import (
	"context"
	"errors"
	"flag"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/google/go-github/v50/github"

	"github.com/golang/glog"
)

var badgePubsub = flag.Bool("badge_pubsub", true, "Process badge pubsub events")

const (
	maxEventWorkers   = 4
	maxEventQueueSize = 16
)

func main() {
	flag.Parse()
	glog.Info("Starting server...")
	eventQueue := make(chan any, maxEventQueueSize)
	for i := 0; i < maxEventWorkers; i++ {
		go runEventWorker(eventQueue, processEvent)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", newWebhookHandler(eventQueue))

	// Determine port for HTTP service.
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
		glog.Infof("Defaulting to port %s", port)
	}

	if *badgePubsub {
		go pullSubscription()
	}

	// Start HTTP server.
	glog.Infof("Listening on port %s", port)
	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
	}
	if err := srv.ListenAndServe(); err != nil {
		glog.Fatal(err)
	}
}

// newWebhookHandler queues actionable events without blocking on a full queue.
func newWebhookHandler(eventQueue chan<- any) http.HandlerFunc {
	return newWebhookHandlerWithSecret(eventQueue, fetchWebhookSecret)
}

func newWebhookHandlerWithSecret(eventQueue chan<- any, fetchSecret func() ([]byte, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		secret, err := fetchSecret()
		// go-github skips signature validation when the secret is empty.
		if err == nil && len(secret) == 0 {
			err = errors.New("empty webhook secret")
		}
		if err != nil {
			glog.Errorf("fetchWebhookSecret error: %s", err)
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}

		event, err := parseEvent(r, secret)
		if err != nil {
			glog.Errorf("parseEvent error: %s", err)
			http.Error(w, "Invalid webhook payload or signature", http.StatusBadRequest)
			return
		}
		if !shouldProcessEvent(event) {
			return
		}
		select {
		case eventQueue <- event:
		default:
			glog.Warningf("Event dropped: queue full (%d queued, %d workers)", maxEventQueueSize, maxEventWorkers)
			http.Error(w, "Service Unavailable", http.StatusServiceUnavailable)
		}
	}
}

// processEvent handles a GitHub Webhook event.
func processEvent(event any) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	t, err := newTrigger(ctx)
	if err != nil {
		glog.Errorf("Setup error: %s", err)
		return
	}

	defer func() {
		if t.pubsubClient != nil {
			t.pubsubClient.Close()
		}
		if t.storClient != nil {
			t.storClient.Close()
		}
	}()

	switch event := event.(type) {
	case *github.PullRequestEvent:
		if event.GetAction() == "opened" || event.GetAction() == "synchronize" {
			if err := t.processPullRequest(ctx, event); err != nil {
				glog.Errorf("ProcessPullRequest PR%d user %q error: %s", event.GetPullRequest().GetNumber(), event.GetPullRequest().GetUser().GetLogin(), err)
				return
			}
		}
	case *github.IssueCommentEvent:
		if event.GetAction() == "created" {
			if err := t.processIssueComment(ctx, event); err != nil {
				glog.Errorf("ProcessIssueComment PR%d comment %d user %q error: %s", event.GetIssue().GetNumber(), event.GetComment().GetID(), event.GetComment().GetUser().GetLogin(), err)
				return
			}
		}
	}
}

// parseEvent returns the validated GitHub event from an HTTP request.
func parseEvent(r *http.Request, webhookSecret []byte) (any, error) {
	payload, err := github.ValidatePayload(r, webhookSecret)
	if err != nil {
		return nil, err
	}

	return github.ParseWebHook(github.WebHookType(r), payload)
}

// fetchWebhookSecret returns the webhookSecret for the running environment.
func fetchWebhookSecret() ([]byte, error) {
	var webhookSecret []byte
	if envWebhookSecret := os.Getenv("GITHUB_WEBHOOK_SECRET"); envWebhookSecret != "" {
		webhookSecret = []byte(envWebhookSecret)
	} else {
		var err error
		webhookSecret, err = os.ReadFile("/etc/secrets/github-webhook-secret/github-webhook-secret")
		if err != nil {
			return nil, err
		}
	}

	return webhookSecret, nil
}

// fetchAPISecret returns the apiSecret for the running environment.
func fetchAPISecret() ([]byte, error) {
	var apiSecret []byte
	if envAPISecret := os.Getenv("GITHUB_API_SECRET"); envAPISecret != "" {
		apiSecret = []byte(envAPISecret)
	} else {
		var err error
		apiSecret, err = os.ReadFile("/etc/secrets/github-api-secret/github-api-secret")
		if err != nil {
			return nil, err
		}
	}
	return apiSecret, nil
}

func shouldProcessEvent(event any) bool {
	switch e := event.(type) {
	case *github.PullRequestEvent:
		return e.GetAction() == "opened" || e.GetAction() == "synchronize"
	case *github.IssueCommentEvent:
		if e.GetAction() != "created" || e.GetIssue().GetPullRequestLinks().GetURL() == "" {
			return false
		}
		if strings.EqualFold(e.GetComment().GetUser().GetLogin(), githubBotName) {
			return false
		}
		body := strings.ToLower(e.GetComment().GetBody())
		for keyword := range triggerKeywords {
			if strings.Contains(body, keyword) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func runEventWorker(queue <-chan any, processFn func(any)) {
	for event := range queue {
		func() {
			defer func() {
				if r := recover(); r != nil {
					glog.Errorf("Recovered panic in processEvent: %v", r)
				}
			}()
			processFn(event)
		}()
	}
}
