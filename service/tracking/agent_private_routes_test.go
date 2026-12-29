package tracking

import (
	"context"
	"net/http"
	"testing"
)

// An authenticated client cannot override the shipped exclusion by submitting
// an analytics entry for an Agent conversation, even with full profile access.
func TestAgentPrivateRoutesRejectAnalyticsEntries(t *testing.T) {
	for _, route := range []string{"pages/agentdetail/agentdetail", "pages/agentdetail/plan-review", "pages/agentdetail/deliverables", "pages/agentdetail/page-book", "pages/agenthistory/agenthistory"} {
		t.Run(route, func(t *testing.T) {
			svc, _ := fixture(t)
			svc.Config.Routes = LoadConfig().Routes
			if _, exists := svc.Config.Routes[route]; !exists {
				t.Fatal("Agent route missing from reviewed inventory")
			}
			entry, err := svc.EnterMiniprogram(context.Background(), EntryInput{
				Route: route, Client: "agent-private-tracking-fixture", Consent: "v1",
			}, 42, MiniprogramProfileAccess{Complete: true})
			if trackingErrorStatus(err) != http.StatusNotFound || entry.Token != "" {
				t.Fatalf("private conversation created a tracking entry: status=%d token-present=%t", trackingErrorStatus(err), entry.Token != "")
			}
		})
	}
}
