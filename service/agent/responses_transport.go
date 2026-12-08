package agent

import (
	"errors"
	"io"
	"mime"
	"net/http"
)

var errResponsesLimit = errors.New("responses size limit")

type responsesRequestState struct {
	started, accepted, terminal bool
	httpStatus                  int
	// Diagnosis only: the most recent stream event when a protocol rejection
	// happens, so the gateway disagreement is visible in the app log.
	lastEventType string
	lastEventRaw  []byte
}

func (s *responsesRequestState) safeError(code string) *ResponsesError {
	knownRejection := false
	switch s.httpStatus {
	case 400, 401, 403, 404, 413, 422, 429:
		knownRejection = !s.accepted
	}
	return &ResponsesError{
		Code: code, HTTPStatus: s.httpStatus, RequestStarted: s.started,
		OutcomeUnknown: s.started && !s.terminal && !knownRejection,
		Retryable:      code == "rate_limited" && s.httpStatus == 429 && !s.accepted,
	}
}

type responsesTransport struct {
	next  http.RoundTripper
	state *responsesRequestState
}

func (t *responsesTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// The SDK's typed request encoder provides a fixed length. Check the final
	// encoded body too, including its stream flag and any SDK-added fields.
	if req.ContentLength <= 0 || req.ContentLength > ResponsesMaxRequestBytes {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, &ResponsesError{Code: "input_too_large"}
	}
	t.state.started = true
	resp, err := t.next.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp == nil || resp.Body == nil {
		return nil, errors.New("responses missing body")
	}
	t.state.httpStatus = resp.StatusCode
	limit := int64(ResponsesMaxStreamBytes)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		mediaType, _, parseErr := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		if parseErr != nil || mediaType != "text/event-stream" {
			_ = resp.Body.Close()
			return nil, errors.New("responses expected event stream")
		}
	} else {
		// Error pages and provider diagnostics never need a model-sized buffer.
		limit = 64 << 10
	}
	if resp.ContentLength > limit {
		_ = resp.Body.Close()
		return nil, errResponsesLimit
	}
	resp.Body = &responsesBoundedBody{ReadCloser: resp.Body, remaining: limit}
	return resp, nil
}

type responsesBoundedBody struct {
	io.ReadCloser
	remaining int64
}

func (b *responsesBoundedBody) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if int64(len(p)) > b.remaining+1 {
		p = p[:b.remaining+1]
	}
	n, err := b.ReadCloser.Read(p)
	if int64(n) > b.remaining {
		return 0, errResponsesLimit
	}
	b.remaining -= int64(n)
	return n, err
}
