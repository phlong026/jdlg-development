package testmysql

import (
	"database/sql"
	"os"
	"testing"
)

// InstallRechargeMembershipSnapshots runs the exact standalone migration in a
// model or route test's disposable schema. Production never runs it at startup.
func InstallRechargeMembershipSnapshots(t *testing.T, db *sql.DB) {
	t.Helper()
	raw, err := os.ReadFile("../sql/manual/recharge_membership_snapshots_v1_up.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(string(raw)); err != nil {
		t.Fatal(err)
	}
}
