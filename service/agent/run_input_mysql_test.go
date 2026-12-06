package agent

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"service/model"
)

func TestAgentRunAdmissionMySQLRawBudgetIncludesHistoryAndFileWrappers(t *testing.T) {
	for _, continued := range []bool{false, true} {
		name := "new_conversation"
		if continued {
			name = "continue_with_history_summary_and_source"
		}
		t.Run(name, func(t *testing.T) {
			db := runProcessorMySQLDB(t)
			if err := model.NewOSSFileModel(db).InitTable(); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			repo := model.NewAgentRunModel(db)
			attachmentRepo := model.NewAgentAttachmentModel(db)
			files := NewAttachmentService(attachmentRepo, &attachmentMemoryStorage{objects: map[string][]byte{}})
			baseCatalog, _ := agentCatalogTestService()
			// Connection panics if admission tries to contact a model provider.
			catalog := &runServiceCatalogFixture{base: baseCatalog}
			cipher, _, _ := runCipherFixture(t)
			service := NewRunService(repo, catalog, cipher, nil)
			in := CreateRunInput{ClientRequestID: "budget_request_0001", ModelCode: "design_pro", Prompt: "根据资料生成中式别墅"}
			state := &RunExecutionContext{Version: 2, RequestPurpose: runPurposePlanning, Prompt: in.Prompt}
			if continued {
				oldPrompt := "原始要求"
				oldAnswer := strings.Repeat("<>&\n已有方案", 50)
				first, err := service.Create(ctx, 1, CreateRunInput{ClientRequestID: "budget_previous_0001", ModelCode: "design_pro", Prompt: oldPrompt})
				if err != nil {
					t.Fatal(err)
				}
				record, err := repo.Find(ctx, 1, first.TaskNo)
				if err != nil {
					t.Fatal(err)
				}
				in.ConversationID = first.ConversationID
				in.SourceArtifactID = "art_" + strings.Repeat("d", 32)
				state.SourceArtifactID, state.SourceArtifactDescription = in.SourceArtifactID, "原成果说明"
				state.SummaryJSON = `{"style":"现代中式"}`
				state.History = []RunHistoryMessage{{Role: "user", Text: oldPrompt}, {Role: "assistant", Text: oldAnswer}}
				for _, query := range []struct {
					sql  string
					args []any
				}{
					{"UPDATE agent_runs SET status='completed' WHERE id=?", []any{record.Run.ID}},
					{"UPDATE agent_messages SET content_text=? WHERE run_id=? AND role='assistant'", []any{oldAnswer, record.Run.ID}},
					{"UPDATE agent_conversations SET summary_json=? WHERE id=?", []any{state.SummaryJSON, record.Run.ConversationID}},
					{"INSERT INTO agent_artifacts(artifact_no,conversation_id,run_id,user_id,artifact_type,description) VALUES(?,?,?,1,'image',?)", []any{in.SourceArtifactID, record.Run.ConversationID, record.Run.ID, state.SourceArtifactDescription}},
				} {
					if _, err := db.ExecContext(ctx, query.sql, query.args...); err != nil {
						t.Fatal(err)
					}
				}
			}
			var inputs []AttachmentInput
			for _, file := range []struct {
				name string
				data []byte
			}{{"first.pdf", attachmentTestPDF}, {"second.pdf", attachmentTestPDF}, {"资料.md", []byte("设计资料<&>\n")}} {
				view, err := files.Upload(ctx, 1, "", file.name, file.data)
				if err != nil {
					t.Fatal(err)
				}
				row, err := attachmentRepo.GetOwned(ctx, 1, view.AttachmentID)
				if err != nil {
					t.Fatal(err)
				}
				input, err := files.Read(ctx, 1, view.AttachmentID)
				if err != nil {
					t.Fatal(err)
				}
				inputs = append(inputs, input)
				in.AttachmentIDs = append(in.AttachmentIDs, view.AttachmentID)
				state.Attachments = append(state.Attachments, RunAttachmentRef{row.AttachmentNo, row.FileName, row.MIMEType, row.FileKind, row.FileSize, row.SHA256})
			}
			// Derive the boundary from the actual outbound message validator using
			// small real uploaded files. Only the locked size metadata is enlarged
			// below; this tests admission, not file reading or PDF interpretation.
			history, text, err := runInitialInput(state)
			if err != nil {
				t.Fatal(err)
			}
			message, err := BuildResponsesUserMessage(text, inputs)
			if err != nil {
				t.Fatal(err)
			}
			budget := responsesInputBudget{raw: len(runIntentInstructions)}
			for _, raw := range append(history, message) {
				if err := validateResponsesInput(raw, &budget, nil, nil); err != nil {
					t.Fatal(err)
				}
			}
			overhead := budget.raw - len(inputs[0].Data) - len(inputs[1].Data)
			secondSize := ResponsesMaxRawInputBytes - attachmentPDFLimit - overhead
			if secondSize <= 0 || secondSize >= attachmentPDFLimit {
				t.Fatal("invalid boundary fixture")
			}
			if _, err := db.Exec("UPDATE agent_attachments SET file_size=? WHERE attachment_no=?", attachmentPDFLimit, in.AttachmentIDs[0]); err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("UPDATE agent_attachments SET file_size=? WHERE attachment_no=?", secondSize+1, in.AttachmentIDs[1]); err != nil {
				t.Fatal(err)
			}
			counts := func() []int {
				t.Helper()
				var out []int
				for _, table := range []string{"agent_conversations", "agent_runs", "agent_messages", "agent_run_steps", "agent_run_events"} {
					var count int
					if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil {
						t.Fatal(err)
					}
					out = append(out, count)
				}
				return out
			}
			before := counts()
			if _, err := service.Create(ctx, 1, in); !errors.Is(err, model.ErrAgentRunInvalid) {
				t.Fatalf("one byte above complete raw budget was admitted: %v", err)
			}
			if !reflect.DeepEqual(before, counts()) {
				t.Fatal("failed admission left a conversation, Run, message, step or event")
			}
			for _, id := range in.AttachmentIDs {
				row, err := attachmentRepo.GetOwned(ctx, 1, id)
				if err != nil || row.RunID != nil || row.ConversationID != nil {
					t.Fatal("failed admission left an input attachment bound")
				}
			}
			if _, err := db.Exec("UPDATE agent_attachments SET file_size=? WHERE attachment_no=?", secondSize, in.AttachmentIDs[1]); err != nil {
				t.Fatal(err)
			}
			receipt, err := service.Create(ctx, 1, in)
			if err != nil || receipt.Reused {
				t.Fatalf("exact raw boundary could not retry the rolled-back key: %v", err)
			}
			record, err := repo.Find(ctx, 1, receipt.TaskNo)
			if err != nil {
				t.Fatal(err)
			}
			sealed, err := cipher.Open(*record)
			if err != nil || len(sealed.History) != len(state.History) || sealed.SummaryJSON != state.SummaryJSON || sealed.SourceArtifactID != state.SourceArtifactID {
				t.Fatal("boundary admission silently discarded context")
			}
			// An acknowledged request must continue to replay without rechecking
			// mutable model availability or enlarging/binding its files again.
			catalog.err = errors.New("fixture model disabled after receipt")
			replayed, err := service.Create(ctx, 1, in)
			if err != nil || !replayed.Reused || replayed.TaskNo != receipt.TaskNo {
				t.Fatal("budget admission broke idempotent receipt recovery")
			}
			encoded, _ := json.Marshal(replayed)
			if strings.Contains(string(encoded), "context_ciphertext") {
				t.Fatal("receipt exposed execution context")
			}
		})
	}
}
