package tracking

import "fmt"

const (
	projectNoteProjectCreationKind = "note_project_creation"
	projectNoteCreationKind        = "note_creation"
)

// Creation receipts are committed with their target inside the existing tenant
// transaction. Keep the original response so a lost HTTP response can be retried
// without creating another record or confusing later edits with the first save.
// A receipt is never authority: replay must still verify current access and the
// project's/note's deletion tombstone before returning its original result.
type projectNoteProjectCreation struct {
	Fingerprint string             `json:"fingerprint"`
	Project     ProjectNoteProject `json:"project"`
}

type projectNoteCreation struct {
	Fingerprint string      `json:"fingerprint"`
	Note        ProjectNote `json:"note"`
}

func projectNoteCreationID(actor int64, target, operationID string) string {
	if operationID == "" {
		return "" // Older clients retain their existing create contract.
	}
	return hash(fmt.Sprintf("%d\x00%s\x00%s", actor, target, operationID))
}
