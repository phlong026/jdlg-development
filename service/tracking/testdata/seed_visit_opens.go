// Run from service with a disposable, empty MySQL 8 database named visit_open:
//
//	go run ./tracking/testdata/seed_visit_opens.go
//
// Supply the loopback TCP DSN via JDLG_OPEN_MYSQL_DSN. Use a fresh database if a
// run is interrupted. This fixture never drops or truncates existing data.
package main

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net"
	"os"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

func main() {
	cfg, err := mysql.ParseDSN(os.Getenv("JDLG_OPEN_MYSQL_DSN"))
	if err != nil {
		log.Fatal("invalid test DSN")
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	if err != nil || cfg.Net != "tcp" || !net.ParseIP(host).IsLoopback() || cfg.DBName != "visit_open" {
		log.Fatal("requires an isolated loopback TCP database named visit_open")
	}
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		log.Fatal("invalid MySQL configuration")
	}
	db := sql.OpenDB(connector)
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	var tables int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE()").Scan(&tables); err != nil {
		log.Fatal(err)
	}
	if tables != 0 {
		log.Fatal("the database must be empty")
	}
	// Use the standard table and its two additional share indexes. A plain
	// CREATE TABLE also fails if another seed starts after the empty check.
	schema, err := os.ReadFile("sql/share_tracking_up.sql")
	if err != nil {
		log.Fatal(err)
	}
	_, columns, ok := strings.Cut(string(schema), "CREATE TABLE IF NOT EXISTS tracking_records (")
	definition, _, end := strings.Cut(columns, ";")
	if !ok || !end {
		log.Fatal("cannot find tracking_records schema")
	}
	create := "CREATE TABLE tracking_records (" + definition
	if _, err = db.ExecContext(ctx, create); err != nil {
		log.Fatal(err)
	}
	for first := 0; first < 1000000; first += 25000 {
		if _, err := db.ExecContext(ctx, seedBatch, first); err != nil {
			log.Fatal(err)
		}
	}
	// The second tenant exercises the real 60,000-open boundary separately.
	for _, query := range []string{seedOverLimit, seedLinks, seedDeleted} {
		if _, err := db.ExecContext(ctx, query); err != nil {
			log.Fatal(err)
		}
	}
	if _, err := db.ExecContext(ctx, `ALTER TABLE tracking_records
		ADD INDEX tracking_kind_share (tenant_id,kind,share_id),
		ADD INDEX tracking_share_actor_page (tenant_id,kind,visitor_key,occurred_at,record_id)`); err != nil {
		log.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, "ANALYZE TABLE tracking_records"); err != nil {
		log.Fatal(err)
	}
	fmt.Println("Seeded 50,000 opens with 19 five-second segments each and 60,021 linked opens in a second tenant.")
}

// Match reviewFixture's clock. The 50,000 sessions span 90 days, with 300
// distinct visitors and 40 works. Record IDs deliberately differ from view IDs.
const seedBatch = `
INSERT INTO tracking_records (tenant_id,kind,record_id,owner_id,visitor_key,session_id,content_id,share_id,occurred_at,payload)
WITH RECURSIVE digits(n) AS (SELECT 0 UNION ALL SELECT n+1 FROM digits WHERE n<999),
samples AS (
 SELECT (?+a.n*1000+b.n) DIV 20 AS i, MOD(b.n,20) AS seg
 FROM digits a CROSS JOIN digits b WHERE a.n<25
), events AS (
 SELECT seg, CONCAT('ev-',LPAD(i,7,'0'),'-',LPAD(seg,2,'0')) AS ev_id,
 CONCAT('read-',LPAD(i,6,'0')) AS view_id, CONCAT('u:',1+MOD(i,300)) AS visitor,
 CONCAT('session-',LPAD(i,6,'0')) AS ses, CONCAT('work-',LPAD(MOD(i,40),3,'0')) AS content,
 TIMESTAMPADD(MICROSECOND,seg*5000000-i*155520000,'2026-10-11 11:58:00.000000') AS event_at
 FROM samples
)
SELECT 'tenant','event',ev_id,'one',visitor,ses,content,'',event_at,JSON_OBJECT(
 'event_type',IF(seg=0,'page_view','visible_segment'),'schema_version',1,'event_id',ev_id,'session_id',ses,
 'page_view_id',view_id,'route_key','pages/contentreader/contentreader','content_id',content,'content_version',1,
 'occurred_at',DATE_FORMAT(event_at,'%Y-%m-%dT%H:%i:%s.%fZ'),'received_at',DATE_FORMAT(event_at,'%Y-%m-%dT%H:%i:%s.%fZ'),
 'visible_delta_ms',IF(seg=0,0,5000),'attribution_status','direct','quality_flags',JSON_ARRAY())
FROM events`

// More than 60,000 distinct opens inside one week, including two removed
// sessions. Use indexed event columns and the same identity link payload as
// the normal reader so checks exercise the real metadata lookups.
const seedOverLimit = `
INSERT INTO tracking_records (tenant_id,kind,record_id,owner_id,visitor_key,session_id,content_id,occurred_at,payload)
WITH RECURSIVE digits(n) AS (SELECT 0 UNION ALL SELECT n+1 FROM digits WHERE n<999),
samples AS (SELECT a.n*1000+b.n AS i FROM digits a CROSS JOIN digits b WHERE a.n*1000+b.n<60021),
events AS (
 SELECT CONCAT('read-',LPAD(i,6,'0')) AS id, CONCAT('a:reader-',1+MOD(i,300)) AS visitor,
 CONCAT('session-',LPAD(i,6,'0')) AS ses, TIMESTAMPADD(SECOND,-8*i,'2026-10-11 11:58:00') AS at_time FROM samples
)
SELECT 'over-limit','event',id,'one',visitor,ses,'work-001',at_time,JSON_OBJECT(
 'event_type','page_view','event_id',id,'session_id',ses,'page_view_id',id,
 'route_key','pages/contentreader/contentreader','content_id','work-001','content_version',1,
 'occurred_at',DATE_FORMAT(at_time,'%Y-%m-%dT%H:%i:%sZ'),'received_at',DATE_FORMAT(at_time,'%Y-%m-%dT%H:%i:%sZ'))
FROM events`

const seedLinks = `
INSERT INTO tracking_records (tenant_id,kind,record_id,occurred_at,payload)
SELECT tenant_id,'identity',session_id,occurred_at,JSON_OBJECT('original_visitor_key',visitor_key,
 'visitor_key',CONCAT('u:',SUBSTRING_INDEX(visitor_key,'-',-1)))
FROM tracking_records WHERE tenant_id='over-limit' AND kind='event'`

const seedDeleted = `
INSERT INTO tracking_records (tenant_id,kind,record_id,occurred_at,payload)
SELECT tenant_id,'deletion_session',session_id,occurred_at,JSON_OBJECT('deleted',TRUE)
FROM tracking_records WHERE tenant_id='over-limit' AND kind='event' AND record_id IN ('read-000003','read-059999')`
