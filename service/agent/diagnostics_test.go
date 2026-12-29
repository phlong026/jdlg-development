package agent

import (
	"bytes"
	"context"
	"io"
	"log"
	"net/http"
	"strings"
	"testing"
)

func TestAgentRejectionLogsExcludePrivateContent(t *testing.T) {
	var output bytes.Buffer
	original := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(original)

	plan := intentTestPlan()
	plan.Target = "private-plan-content"
	logIntentRejection("resolve", &RunExecutionContext{
		SourceArtifactID: "private-source-id", Pending: &RunResponseCheckpoint{Text: intentTestJSON(t, plan)},
	})

	for _, stream := range []string{
		responsesTestEvent(`{"type":"response.output_text.delta","delta":"private-message"}`),
		responsesTestTerminal("completed", `{"type":"message","id":"private-item-id!","role":"private-role","status":"completed"}`, responsesTestUsage),
	} {
		adapter := responsesTestAdapter(t, responsesTestTransport(func(*http.Request) (*http.Response, error) {
			return responsesTestReply(io.NopCloser(strings.NewReader(stream)), http.StatusOK), nil
		}))
		_, err := adapter.Respond(context.Background(), responsesTestRequest(t), nil)
		responsesAssertError(t, err, "protocol_error")
	}

	if strings.Contains(output.String(), "private-") {
		t.Fatal("rejection diagnostics exposed private planner or response data")
	}
	for _, field := range []string{"stage=resolve", "code=protocol_error", "http=200"} {
		if !strings.Contains(output.String(), field) {
			t.Errorf("missing safe rejection context %q", field)
		}
	}
}
