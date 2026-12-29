package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
)

// The four durable job rows are the journal. A second write after submission
// would create another lost-acknowledgement window. No method here sends,
// settles, refunds, or claims work.
type OutcomeQuery struct {
	Kind, Tenant, ID, After string
	Limit                   int
}

type ExternalOutcome struct {
	ID          string   `json:"request_id"`
	Status      string   `json:"status"`
	Dispatch    string   `json:"dispatch"`
	Upstream    []string `json:"upstream_ids,omitempty"`
	HasResult   bool     `json:"has_result"`
	Action      string   `json:"next_action"`
	UpdatedMS   int64    `json:"updated_ms"`
	NextCheckMS int64    `json:"next_check_ms,omitempty"`
}
type OutcomePage struct {
	Kind  string            `json:"kind"`
	Items []ExternalOutcome `json:"items"`
	After string            `json:"after,omitempty"`
}

type outcomeSource struct {
	table, key, open, facts string
	tenant                  bool
}

const drawUnsentEvidence = `agent_dispatched_at IS NULL AND IF(agent_run_id IS NULL,status='pending' AND agent_dispatch_state IS NULL AND agent_tool_call_id IS NULL,agent_dispatch_state='queued' AND agent_tool_call_id IS NOT NULL AND status IN ('pending','processing'))`

// The first two stores use the database clock. The other two write UTC into
// DATETIME, independently of the server and client session time zones.
var outcomeSources = map[string]outcomeSource{
	"video": {"ai_video_studio_tasks", "id", "status IN ('queued','submitting','submitted','running','uncertain')",
		`UNIX_TIMESTAMP(updated_at)*1000, UNIX_TIMESTAMP(GREATEST(COALESCE(lease_until,updated_at),COALESCE(next_poll_at,updated_at)))*1000,
  status='queued', external_id, COALESCE(result_url,'')<>'' OR stable_media_id<>'',
  IF(stable_media_id<>'' AND COALESCE(result_url,'')='','media_only','')`, false},
	"draw": {"ai_tasks", "task_no", "(status IN ('pending','processing','running') OR (status='failed' AND JSON_UNQUOTE(JSON_EXTRACT(IF(JSON_VALID(result_payload),result_payload,'{}'),'$.error_code'))='provider_outcome_unknown'))",
		`UNIX_TIMESTAMP(updated_at)*1000, NULL,
  ` + drawUnsentEvidence + `,
  '', FALSE, IF(OCTET_LENGTH(result_payload)>262144,'invalid',COALESCE(result_payload,''))`, false},
	"import": {"content_import_jobs", "import_id", "status IN ('queued','resolving','downloading','uncertain','review')",
		`TIMESTAMPDIFF(MICROSECOND,'1970-01-01',updated_at) DIV 1000,TIMESTAMPDIFF(MICROSECOND,'1970-01-01',lease_until) DIV 1000,
  NOT request_sent AND (status='queued' OR status='resolving' AND lease_until IS NOT NULL), '', resolution_json IS NOT NULL OR content_id<>'',''`, true},
	"notice": {"mini_notification_deliveries", "delivery_id", "status IN ('pending','processing','unknown')",
		`TIMESTAMPDIFF(MICROSECOND,'1970-01-01',updated_at) DIV 1000,TIMESTAMPDIFF(MICROSECOND,'1970-01-01',COALESCE(lease_until,next_attempt_at)) DIV 1000,
  status='pending' OR (status='processing' AND lease_until IS NOT NULL AND BINARY LEFT(lease_token,7)='unsent:'
    AND OCTET_LENGTH(lease_token)=39 AND RIGHT(lease_token,32) REGEXP '^[0-9a-f]{32}$'
    AND BINARY lease_token=BINARY LOWER(lease_token)),
  provider_msg_id, provider_status<>'' OR provider_received_at IS NOT NULL, ''`, true},
}

var errOutcomeQuery = errors.New("invalid outcome inspection")

// InspectExternalOutcomes reads one bounded page of open work, or an exact
// request (including terminal records) for confirmation after a lost reply.
func InspectExternalOutcomes(ctx context.Context, db *sql.DB, q OutcomeQuery) (OutcomePage, error) {
	src, ok := outcomeSources[q.Kind]
	if !ok || db == nil || q.Limit < 1 || q.Limit > 100 || q.ID != "" && q.After != "" || src.tenant != (q.Tenant != "") || len(q.Tenant) > 64 || len(q.ID) > 191 || len(q.After) > 191 {
		return OutcomePage{}, errOutcomeQuery
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return OutcomePage{}, err
	}
	defer tx.Rollback()
	// All SQL fragments are fixed above. No user-supplied identifiers.
	query := "SELECT " + src.key + ",status," + src.facts + " FROM " + src.table + " WHERE "
	args := make([]any, 0, 5)
	if src.tenant {
		query += "tenant_id=? AND BINARY tenant_id=BINARY ? AND "
		args = append(args, q.Tenant, q.Tenant)
	}
	if q.ID != "" {
		query += src.key + "=? AND BINARY " + src.key + "=BINARY ?"
		args = append(args, q.ID, q.ID)
	} else {
		query += src.open + " AND " + src.key + ">?"
		args = append(args, q.After)
	}
	query += " ORDER BY " + src.key + " LIMIT ?"
	args = append(args, q.Limit+1)
	rows, err := tx.QueryContext(ctx, query, args...)
	if q.Kind == "draw" && aiDrawMissingColumn(err) {
		// A legacy ordinary-only database can lack the Agent migration. Never
		// infer a safe re-dispatch from the absence of those columns.
		rows, err = tx.QueryContext(ctx, strings.Replace(query, drawUnsentEvidence, "FALSE", 1), args...)
	}
	if err != nil {
		return OutcomePage{}, err
	}
	defer rows.Close()
	page := OutcomePage{Kind: q.Kind, Items: make([]ExternalOutcome, 0, q.Limit)}
	for rows.Next() {
		if len(page.Items) == q.Limit {
			page.After = page.Items[len(page.Items)-1].ID
			break
		}
		var r ExternalOutcome
		var next sql.NullInt64
		var unsent sql.NullBool
		var external, evidence string
		if err := rows.Scan(&r.ID, &r.Status, &r.UpdatedMS, &next, &unsent, &external, &r.HasResult, &evidence); err != nil {
			return OutcomePage{}, err
		}
		r.NextCheckMS = max(r.UpdatedMS, next.Int64)
		r.classify(q.Kind, unsent.Bool, external, evidence)
		page.Items = append(page.Items, r)
	}
	if err := rows.Close(); err != nil {
		return OutcomePage{}, err
	}
	if err := rows.Err(); err != nil {
		return OutcomePage{}, err
	}
	if err := tx.Commit(); err != nil {
		return OutcomePage{}, err
	}
	return page, nil
}

func (r *ExternalOutcome) classify(kind string, unsent bool, external, evidence string) {
	// No automatic retry follows from elapsed time or a missing receipt.
	r.Dispatch, r.Action = "possible", "verify"
	manual := kind == "video" && evidence == "media_only" && r.Status != "completed" && r.Status != "succeeded"
	if kind == "draw" && evidence != "" {
		unsent = false
		var data struct {
			Execution struct {
				ExternalID  string   `json:"external_task_id"`
				ExternalIDs []string `json:"external_task_ids"`
			} `json:"execution_meta"`
			Storage    json.RawMessage `json:"agent_storage"`
			Generated  int64           `json:"generated_count"`
			Settlement string          `json:"settlement_status"`
			ErrorCode  string          `json:"error_code"`
		}
		if json.Unmarshal([]byte(evidence), &data) != nil {
			return
		}
		ids, err := aiDrawExternalReceipts(evidence, 3)
		if err != nil {
			return
		}
		r.Upstream = ids
		r.HasResult = data.Generated > 0 || len(data.Storage) > 0 && string(data.Storage) != "null"
		external = data.Execution.ExternalID
		// Ordinary asynchronous image batches keep the first job ID in the
		// legacy field. Do not lose the remaining accepted jobs on a lost poll.
		if jobs := data.Execution.ExternalIDs; len(jobs) > 0 {
			if len(ids) > 0 || len(jobs) > 3 || jobs[0] != external {
				return
			}
			for i, id := range jobs {
				if !ValidAgentDrawExternalID(id) || slices.Contains(jobs[:i], id) {
					return
				}
			}
			r.Upstream = jobs
			external = ""
		}
		manual = data.Settlement == "uncertain" || data.ErrorCode == "provider_outcome_unknown"
	}
	if external != "" {
		// Opaque URLs, signed paths and malformed IDs never belong in a report.
		if len(external) > 191 || strings.Trim(external, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.:-") != "" {
			return
		}
		if len(r.Upstream) > 0 {
			if r.Upstream[len(r.Upstream)-1] != external {
				return
			}
		} else {
			r.Upstream = []string{external}
		}
	}
	if len(r.Upstream) > 0 || r.HasResult {
		r.Dispatch = "acknowledged"
	}
	if manual {
		return
	}
	switch {
	case kind == "video" && (r.Status == "succeeded" || r.Status == "completed" || r.Status == "failed" || r.Status == "cancelled"),
		kind == "draw" && aiDrawTerminal(r.Status),
		kind == "notice" && (r.Status == "accepted" || r.Status == "failed" || r.Status == "cancelled"),
		kind == "import" && (r.Status == "ready" || r.Status == "failed" || r.Status == "blocked" || r.Status == "reconciled" || r.Status == "removed"):
		r.Action, r.NextCheckMS = "closed", 0
		if r.Status == "accepted" || r.Status == "succeeded" || r.Status == "completed" || r.Status == "success" || r.Status == "ready" {
			r.Dispatch = "acknowledged"
		}
	case r.Dispatch == "possible" && unsent:
		r.Dispatch, r.Action = "not_sent", "worker"
	case kind == "video" && r.Status != "queued" && r.HasResult, kind == "import" && r.Status == "downloading" && r.HasResult:
		r.Action = "resume_result"
	case kind == "video" && r.Status != "queued" && len(r.Upstream) > 0:
		r.Action = "poll"
	}
}
