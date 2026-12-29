package model

import (
	"testing"

	"service/internal/testmysql"
)

func TestStoneRecordListPageKeepsExactOrderAndHasMore(t *testing.T) {
	db := testmysql.Open(t, "JDLG_WALLET_TEST_MYSQL_DSN")
	records := NewStoneRecordModel(db)
	if err := records.InitTable(); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`
		INSERT INTO stone_records(user_id,type,amount,scene_desc,remark,created_at)
		VALUES
		 (41,'consume',1,'first','', '2026-01-01 00:00:00'),
		 (41,'recharge',2,'same-time-high-id','', '2026-01-02 00:00:00'),
		 (41,'checkin',3,'same-time-low-id','', '2026-01-02 00:00:00'),
		 (42,'consume',99,'other-user','', '2026-01-03 00:00:00')`); err != nil {
		t.Fatal(err)
	}

	list, total, err := records.List(41, "all", 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != 3 || len(list) != 2 || list[0].ID != 3 || list[1].ID != 2 {
		t.Fatalf("exact List changed: total=%d ids=%v", total, stoneRecordIDs(list))
	}

	page, err := records.ListPage(41, "all", 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !page.HasMore || len(page.Records) != 2 || page.Records[0].ID != 3 || page.Records[1].ID != 2 {
		t.Fatalf("first bounded page: hasMore=%v ids=%v", page.HasMore, stoneRecordIDs(page.Records))
	}

	last, err := records.ListPage(41, "all", 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if last.HasMore || len(last.Records) != 1 || last.Records[0].ID != 1 {
		t.Fatalf("last bounded page: hasMore=%v ids=%v", last.HasMore, stoneRecordIDs(last.Records))
	}

	typed, err := records.ListPage(41, "recharge", 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if typed.HasMore || len(typed.Records) != 1 || typed.Records[0].Type != "recharge" {
		t.Fatalf("typed bounded page: hasMore=%v records=%v", typed.HasMore, typed.Records)
	}
}

func stoneRecordIDs(records []*StoneRecord) []int64 {
	ids := make([]int64, 0, len(records))
	for _, record := range records {
		ids = append(ids, record.ID)
	}
	return ids
}
