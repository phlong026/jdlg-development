package model

import (
	"testing"
)

func TestImageAttemptSchemaMySQL(t *testing.T) {
	db := agentDrawTestDB(t, false)
	if err := NewAITaskModel(db).InitTable(); err != nil {
		t.Fatal(err)
	}
	const q = "INSERT INTO ai_image_attempts (task_no,slot,attempt,model,quality,estimated_usd) VALUES('schema-test',1,1,'gpt-image-2.6-web','2K',0.03)"
	if _, err := db.Exec(q); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(q); err == nil {
		t.Fatal("duplicate dispatch accepted")
	}
	var actual *float64
	var state string
	if err := db.QueryRow("SELECT actual_usd,state FROM ai_image_attempts WHERE task_no='schema-test'").Scan(&actual, &state); err != nil || actual != nil || state != "pending" {
		t.Fatalf("new assignment must be unconfirmed, got %s %v %v", state, actual, err)
	}
}
