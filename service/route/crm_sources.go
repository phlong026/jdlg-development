package route

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"service/model"
)

// The lead and followups are the durable outbox. The checkpoint records both
// what CRM acknowledged and the last attempted payload, including lost replies.
var crmSourceWorker sync.Mutex

const crmSourceJoin = ` FROM customer_leads l
 LEFT JOIN users u ON u.id=l.user_id
 LEFT JOIN business_contact_consents bc ON bc.user_id=l.user_id AND l.phone_source='account_bound'
 LEFT JOIN customer_lead_crm_delivery d ON d.lead_id=l.id`

// The same, consent-filtered projection feeds the candidate scan and the
// transaction that prepares a delivery. JSON framing preserves field boundaries.
func crmSourceFields() string {
	return `l.name,` + model.CustomerLeadExportablePhoneSQL("l") + `,l.wechat,COALESCE(l.demand_summary,''),
 l.user_id,l.source,l.created_at,LOWER(TRIM(l.intent_level)),COALESCE(u.unionid,'')`
}

// A consent change invalidates any prior copy, even when both old and new
// exports are empty. The consent metadata stays in the local checkpoint only.
func crmSourceHash(identity string) string {
	return `SHA2(JSON_ARRAY(` + crmSourceFields() + `,` + identity + `,bc.accepted,bc.revision,bc.purpose,bc.consent_version),256)`
}

func syncCRMLeads(db *sql.DB) error {
	if !crmSourceWorker.TryLock() {
		return nil
	}
	defer crmSourceWorker.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	// A changed projection (especially a withdrawal) supersedes a failed
	// attempt immediately. Identical retries still observe the five-minute delay.
	rows, err := db.QueryContext(ctx, `SELECT l.id`+crmSourceJoin+`
 WHERE d.lead_id IS NULL OR IF(d.pending_hash='',d.source_hash,d.pending_source_hash)<>`+crmSourceHash("COALESCE(l.identity_type,'')")+`
 OR ((d.next_attempt_at IS NULL OR d.next_attempt_at<=NOW()) AND
 (d.customer_id='' OR d.pending_hash<>'' OR EXISTS(SELECT 1 FROM customer_lead_followups f
 WHERE f.lead_id=l.id AND f.id>d.history_cursor))) ORDER BY l.id LIMIT 20`)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, id := range ids {
		delivery, err := prepareCRMDelivery(ctx, db, id)
		if err != nil {
			return err
		}
		if delivery == nil {
			continue
		}
		status, data, _, remoteErr := crmRemote(ctx, "POST", "/ingest/miniprogram", "@source", 1, nil, delivery.body)
		var ack struct {
			CustomerID string `json:"customerId"`
			ExternalID string `json:"externalId"`
			Revision   int64  `json:"sourceRevision"`
		}
		valid := remoteErr == nil && status == http.StatusOK && json.Unmarshal(data, &ack) == nil &&
			strings.TrimSpace(ack.CustomerID) != "" && ack.ExternalID == strconv.FormatInt(id, 10) && ack.Revision == delivery.revision
		if valid {
			_, err = db.ExecContext(ctx, `UPDATE customer_lead_crm_delivery
 SET customer_id=?,source_hash=pending_source_hash,history_cursor=GREATEST(history_cursor,?),
 pending_hash='',pending_source_hash='',last_error='',next_attempt_at=NULL,synced_at=NOW()
 WHERE lead_id=? AND source_revision=? AND pending_hash=?`, ack.CustomerID, delivery.cursor, id, delivery.revision, delivery.digest)
		} else {
			// Never persist CRM response bodies. A late failure cannot reopen an
			// acknowledged delivery, or put a newer revision into backoff.
			_, err = db.ExecContext(ctx, `UPDATE customer_lead_crm_delivery
 SET attempts=attempts+1,last_error=?,next_attempt_at=DATE_ADD(NOW(),INTERVAL 5 MINUTE)
 WHERE lead_id=? AND source_revision=? AND pending_hash=?`, "客户服务接入失败，HTTP "+strconv.Itoa(status), id, delivery.revision, delivery.digest)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

type crmDelivery struct {
	revision, cursor int64
	digest           string
	body             []byte
}

// Serialize revision allocation across workers, never across the HTTP call.
// Re-read after taking the row lock so an older scan cannot win a newer revision.
func prepareCRMDelivery(ctx context.Context, db *sql.DB, id int64) (*crmDelivery, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `INSERT INTO customer_lead_crm_delivery(lead_id) VALUES(?)
 ON DUPLICATE KEY UPDATE lead_id=lead_id`, id); err != nil {
		return nil, err
	}
	var l struct {
		name, phone, wechat, summary, channel, identity, intent, unionid string
		userID                                                           int64
		createdAt                                                        time.Time
	}
	var revision, cursor int64
	var sourceHash, ackedHash, pendingHash, pendingSourceHash string
	var deferred bool
	fields := crmSourceFields()
	err = tx.QueryRowContext(ctx, `SELECT `+fields+`,COALESCE(l.identity_type,''),
 `+crmSourceHash("COALESCE(l.identity_type,'')")+`,
 d.source_revision,d.history_cursor,d.source_hash,d.pending_hash,d.pending_source_hash,
 COALESCE(d.next_attempt_at>NOW(),0)`+crmSourceJoin+` WHERE l.id=?`, id).Scan(
		&l.name, &l.phone, &l.wechat, &l.summary, &l.userID, &l.channel, &l.createdAt, &l.intent, &l.unionid, &l.identity,
		&sourceHash, &revision, &cursor, &ackedHash, &pendingHash, &pendingSourceHash, &deferred)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if deferred && pendingSourceHash == sourceHash {
		return nil, nil
	}
	history, next, err := crmLeadHistory(ctx, tx, id, cursor)
	if err != nil {
		return nil, err
	}
	if pendingHash == "" && sourceHash == ackedHash && next == cursor {
		return nil, nil
	}
	payload := map[string]any{
		"history": history, "submittedBy": strconv.FormatInt(l.userID, 10), "channel": crmSourceText(l.channel, 64),
		"identityType": crmSourceText(l.identity, 32), "createdAt": l.createdAt.UTC().Format(time.RFC3339),
		"intent": crmIntent(l.intent), "unionid": crmSourceText(l.unionid, 64), "externalId": strconv.FormatInt(id, 10),
		"name": l.name, "phone": l.phone, "wechat": crmSourceText(l.wechat, 80), "summary": crmSourceText(l.summary, 2000),
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	if pendingHash != digest {
		revision++
	}
	payload["sourceRevision"] = revision
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE customer_lead_crm_delivery
 SET source_revision=?,pending_hash=?,pending_source_hash=?,next_attempt_at=NULL WHERE lead_id=?`, revision, digest, sourceHash, id); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return &crmDelivery{revision: revision, cursor: next, digest: digest, body: body}, nil
}

// crmIntent 只放行 CRM 认识的三档意向；其余一律不传，由 CRM 记为"待判断"，
// 避免把线索里的默认值当成系统判断过的结论。
func crmIntent(level string) string {
	switch v := strings.ToLower(strings.TrimSpace(level)); v {
	case "high", "medium", "low":
		return v
	}
	return ""
}

func registerCRMSources(g *gin.RouterGroup, db *sql.DB) {
	if db == nil {
		return
	}
	// 表结构由 sql/customer_lead_crm_delivery_up.sql 在部署时创建；
	// 运行期只探测 readiness，缺失时降级为接口 503 与停用 worker。
	var columnCount int
	schemaErr := db.QueryRow("SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='customer_lead_crm_delivery' AND column_name IN ('history_cursor','source_revision','pending_hash','pending_source_hash')").Scan(&columnCount)
	if schemaErr == nil && columnCount != 4 {
		schemaErr = errors.New("customer_lead_crm_delivery 表结构不完整，请检查来源同步迁移")
	}
	g.GET("/source-sync", func(c *gin.Context) {
		access, ok := c.Get("management.access")
		if !ok || access.(managementAccess).Scope != "platform_admin" {
			crmError(c, 403, "仅平台管理员可查看来源接入")
			return
		}
		if schemaErr != nil {
			crmError(c, 503, "来源接入表未就绪")
			return
		}
		var total, done, failed int64
		if err := db.QueryRowContext(c.Request.Context(), `SELECT COUNT(*),COALESCE(SUM(d.customer_id<>'' AND d.pending_hash='' AND d.source_hash=`+crmSourceHash("COALESCE(l.identity_type,'')")+`),0),COALESCE(SUM(d.last_error<>''),0)`+crmSourceJoin).Scan(&total, &done, &failed); err != nil {
			crmError(c, 503, "来源状态读取失败")
			return
		}
		var historyPending int64
		if err := db.QueryRowContext(c.Request.Context(), "SELECT COUNT(*) FROM customer_lead_followups f LEFT JOIN customer_lead_crm_delivery d ON d.lead_id=f.lead_id WHERE f.id>COALESCE(d.history_cursor,0)").Scan(&historyPending); err != nil {
			crmError(c, 503, "历史跟进同步状态读取失败")
			return
		}
		c.JSON(200, gin.H{"code": 0, "data": gin.H{"historyPending": historyPending, "total": total, "delivered": done, "failed": failed, "pending": total - done, "enabled": crmEnabled()}})
	})
	if schemaErr != nil || !crmEnabled() {
		return
	}
	go func() {
		for {
			if err := syncCRMLeads(db); err != nil {
				log.Printf("CRM source checkpoint unavailable; will retry: %v", err)
			}
			time.Sleep(time.Minute)
		}
	}()
}

func crmSourceText(s string, limit int) string {
	// Java validates UTF-16 lengths; non-BMP characters consume two units.
	units := 0
	for pos, r := range s {
		step := 1
		if r > 0xffff {
			step = 2
		}
		if units+step > limit {
			return s[:pos]
		}
		units += step
	}
	return s
}
func crmLeadHistory(ctx context.Context, db *sql.Tx, id, cursor int64) ([]map[string]any, int64, error) {
	rows, err := db.QueryContext(ctx, `SELECT id,operator_id,operator_name,COALESCE(remark,''),status,created_at FROM customer_lead_followups WHERE lead_id=? AND id>? ORDER BY id LIMIT 5`, id, cursor)
	if err != nil {
		return nil, cursor, err
	}
	defer rows.Close()
	history := []map[string]any{}
	for rows.Next() {
		var rid, operator int64
		var name, remark, status string
		var created time.Time
		if err = rows.Scan(&rid, &operator, &name, &remark, &status, &created); err != nil {
			return nil, cursor, err
		}
		history = append(history, map[string]any{"externalId": strconv.FormatInt(rid, 10), "operator": "legacy-" + strconv.FormatInt(operator, 10), "content": crmSourceText("原小程序跟进（"+name+"，原状态 "+status+"）："+remark, 2000), "createdAt": created.UTC().Format(time.RFC3339)})
		cursor = rid
	}
	return history, cursor, rows.Err()
}
