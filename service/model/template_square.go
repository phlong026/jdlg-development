package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/go-sql-driver/mysql"
	"github.com/redis/go-redis/v9"
)

// Square selection is intentionally stricter than the older category API.
// The Mini Program trims ECMAScript whitespace and compares case-sensitively.
// Blank child tags match only when that level is unfiltered.
const squareSpace = "\t\n\v\f\r \u00a0\u1680\u2000-\u200a\u2028\u2029\u202f\u205f\u3000\ufeff"
const trimSquareTag = "^[" + squareSpace + "]+|[" + squareSpace + "]+$"

type SquareSelection struct {
	Main, Sub, Third, Keyword string
	Snapshot                  int64
}

var ErrSquareSnapshotExpired = errors.New("square snapshot expired")

type SquareResult struct {
	Items           []*Template
	Total, Snapshot int64
	HasMore         bool
}

func (f SquareSelection) predicate(indexed bool) (string, []any) {
	where := " WHERE status='published' AND publish_scope='square'"
	args := make([]any, 0, 8)
	for _, field := range []struct{ column, value string }{{"main", f.Main}, {"sub", f.Sub}, {"third", f.Third}} {
		if field.value == "" {
			continue
		}
		if indexed {
			where += " AND square_" + field.column + " = CAST(? AS BINARY)"
		} else {
			where += " AND CAST(REGEXP_REPLACE(" + field.column + "_tab, ?, '') AS BINARY) = CAST(? AS BINARY)"
			args = append(args, trimSquareTag)
		}
		args = append(args, field.value)
	}
	if f.Keyword != "" {
		// Match raw legacy descriptions only here. Assistant searches remove
		// hidden prompts before matching. Neither response exposes a prompt.
		like := "%" + f.Keyword + "%"
		where += " AND (name LIKE ? OR description LIKE ?)"
		args = append(args, like, like)
	}
	return where, args
}

// Read IDs only. Deployments can add or drop the optional generated index
// independently. Retry only a missing column, with identical filter semantics.
func (m *TemplateModel) squareIDs(ctx context.Context, f SquareSelection) ([]int64, error) {
	order := ""
	if f.Snapshot == 0 {
		rank := "like_count"
		if f.Keyword != "" {
			rank = "download_count"
		}
		order = " ORDER BY " + rank + " DESC, created_at DESC, id DESC"
	}
	query := func(indexed bool) (*sql.Rows, error) {
		where, args := f.predicate(indexed)
		return m.DB.QueryContext(ctx, "SELECT id FROM templates"+where+order, args...)
	}
	rows, err := query(true)
	var missing *mysql.MySQLError
	if errors.As(err, &missing) && missing.Number == 1054 {
		rows, err = query(false)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func squareRankID(raw []byte) int64 {
	digest := sha256.Sum256(raw)
	return max(1, int64(binary.BigEndian.Uint64(digest[:8])&math.MaxInt64))
}

// The existing public search accepts LIKE patterns. Distinct searches and page
// sizes can produce identical ranks. Store a rank once, with tiny per-selection
// references. Budget new bytes (including a per-key allowance) atomically in
// fixed 1 and 30 minute windows, and let existing pages continue during bursts.
// All keys have one hash tag and a TTL. Reuse does not extend a rank forever.
var saveSquareRank = redis.NewScript(`
local prior = redis.call("GET", KEYS[1])
if prior and prior ~= ARGV[1] then return -1 end
local ttl = redis.call("TTL", KEYS[1])
if ttl >= 900 and redis.call("TTL", KEYS[2]) >= 900 then return 1 end
local cost = 1024
if ttl < 900 then cost = cost + string.len(ARGV[1]) end
if tonumber(redis.call("GET",KEYS[3]) or 0) + cost > 67108864 or
   tonumber(redis.call("GET",KEYS[4]) or 0) + cost > 8388608 then return 0 end
if redis.call("INCRBY",KEYS[3],cost) == cost then redis.call("EXPIRE",KEYS[3],1800) end
if redis.call("INCRBY",KEYS[4],cost) == cost then redis.call("EXPIRE",KEYS[4],60) end
if ttl < 900 then
  ttl = 1800
  redis.call("SET",KEYS[1],ARGV[1],"EX",ttl)
end
redis.call("SET",KEYS[2],"1","EX",ttl)
redis.call("SET",KEYS[5],"1","EX",ttl)
return 1
`)

var ErrSquareRankCapacity = errors.New("square ranking at capacity")

const squarePrefix = "square:{ranks}:"

// Check capacity before issuing an anonymous ranking query. The final script
// accounts for the actual size atomically, including concurrent reservations.
// The recent-selection marker is for admission only, never an authority for
// live total, price, visibility or the order on a new first page.
var admitSquareRank = redis.NewScript(`
if redis.call("EXISTS",KEYS[3]) == 1 then return 1 end
if tonumber(redis.call("GET",KEYS[1]) or 0) + 1024 > 67108864 or
   tonumber(redis.call("GET",KEYS[2]) or 0) + 1024 > 8388608 then return 0 end
return 1
`)

// Charge the owner of each actual scan, including repeated or empty searches.
// Reserve an independent allowance for readers with validated snapshots so
// first-page bursts cannot consume their entire minute of scan capacity.
var admitSquareScan = redis.NewScript(`
if tonumber(redis.call("GET",KEYS[1]) or 0) >= 1200 then return 0 end
if redis.call("INCR",KEYS[1]) == 1 then redis.call("EXPIRE",KEYS[1],60) end
return 1
`)

type squareRead struct {
	done chan struct{}
	ids  []int64
	err  error
}

// Share only overlapping reads. A time-based cache of a fresh first page
// would hide newly published or withdrawn templates. Bound database scans
// independently of the number of distinct search terms or page sizes.
func (m *TemplateModel) readSquareIDs(ctx context.Context, f SquareSelection) ([]int64, error) {
	key := f
	if key.Snapshot != 0 {
		key.Snapshot = 1
	}
	read := &squareRead{done: make(chan struct{})}
	if current, loaded := m.squareReads.LoadOrStore(key, read); loaded {
		pending := current.(*squareRead)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-pending.done:
			return pending.ids, pending.err
		}
	}
	defer close(read.done)
	defer m.squareReads.Delete(key)
	if m.squareSlots != nil {
		select {
		case m.squareSlots <- struct{}{}:
			defer func() { <-m.squareSlots }()
		case <-ctx.Done():
			read.err = ctx.Err()
			return nil, read.err
		default:
			read.err = ErrSquareRankCapacity
			return nil, read.err
		}
	}
	bucket := squarePrefix + "scans"
	if f.Snapshot != 0 {
		bucket = squarePrefix + "continuations"
	}
	ok, err := admitSquareScan.Run(ctx, m.SquareSnapshots, []string{bucket}).Int()
	if err != nil {
		read.err = err
		return nil, err
	}
	if ok != 1 {
		read.err = ErrSquareRankCapacity
		return nil, read.err
	}
	read.ids, read.err = m.squareIDs(ctx, f)
	return read.ids, read.err
}

func (m *TemplateModel) squareRank(ctx context.Context, f SquareSelection, scope string, live []int64) ([]int64, int64, error) {
	if f.Snapshot == 0 && len(live) == 0 {
		return nil, 0, nil
	}
	const prefix = squarePrefix
	var err error
	snapshot := f.Snapshot
	var raw []byte
	if snapshot == 0 {
		raw, err = json.Marshal(live)
		if err != nil {
			return nil, 0, err
		}
		snapshot = squareRankID(raw)
	}
	key := fmt.Sprintf("%sv1:%d", prefix, snapshot)
	ref := key + ":" + scope
	if f.Snapshot == 0 {
		result, err := saveSquareRank.Run(ctx, m.SquareSnapshots, []string{key, ref, prefix + "window", prefix + "minute", prefix + "seen:" + scope}, raw).Int()
		if err != nil {
			return nil, 0, err
		}
		if result == 0 {
			return nil, 0, ErrSquareRankCapacity
		}
		if result != 1 {
			return nil, 0, errors.New("conflicting square rank")
		}
		return live, snapshot, nil
	}
	values, err := m.SquareSnapshots.MGet(ctx, key, ref).Result()
	if err != nil {
		return nil, 0, err
	}
	if len(values) != 2 || values[0] == nil || values[1] != "1" {
		return nil, 0, ErrSquareSnapshotExpired
	}
	saved, ok := values[0].(string)
	if !ok || squareRankID([]byte(saved)) != snapshot {
		return nil, 0, errors.New("invalid square ranking")
	}
	var rank []int64
	if err = json.Unmarshal([]byte(saved), &rank); err != nil {
		return nil, 0, err
	}
	return rank, snapshot, nil
}

func (m *TemplateModel) SquarePage(ctx context.Context, f SquareSelection, limit, offset int) (SquareResult, error) {
	var out SquareResult
	if m.SquareSnapshots == nil {
		return out, errors.New("square snapshot storage unavailable")
	}
	// Include identical readers waiting on a shared scan in the request cap.
	if m.squareClients != nil {
		select {
		case m.squareClients <- struct{}{}:
			defer func() { <-m.squareClients }()
		default:
			return out, ErrSquareRankCapacity
		}
	}
	selection, err := json.Marshal([]any{f.Main, f.Sub, f.Third, f.Keyword, limit})
	if err != nil {
		return out, err
	}
	scope := fmt.Sprintf("%x", sha256.Sum256(selection))
	var rank, live []int64
	snapshot := f.Snapshot
	if snapshot == 0 {
		ok, err := admitSquareRank.Run(ctx, m.SquareSnapshots, []string{squarePrefix + "window", squarePrefix + "minute", squarePrefix + "seen:" + scope}).Int()
		if err != nil {
			return out, err
		}
		if ok != 1 {
			return out, ErrSquareRankCapacity
		}
	} else {
		rank, _, err = m.squareRank(ctx, f, scope, nil)
		if err != nil {
			return out, err
		}
	}
	live, err = m.readSquareIDs(ctx, f)
	if err != nil {
		return out, err
	}
	if snapshot == 0 {
		rank, snapshot, err = m.squareRank(ctx, f, scope, live)
		if err != nil {
			return out, err
		}
	}
	out.Snapshot = snapshot
	// Removing a result must never move a later entry into an earlier page.
	// The live total may shrink, so has_more derives from the original slots.
	allowed := make(map[int64]bool, len(live))
	for _, id := range live {
		allowed[id] = true
	}
	page := make([]int64, 0, limit)
	for i, id := range rank {
		if !allowed[id] {
			continue
		}
		out.Total++
		if i < offset {
			continue
		}
		if i-offset >= limit {
			out.HasMore = true
			continue
		}
		page = append(page, id)
	}
	if len(page) == 0 {
		return out, nil
	}
	where, args := f.predicate(false)
	marks := sqlPlaceholders(len(page))
	values := int64SQLArgs(page)
	args = append(append(args, values...), values...)
	out.Items, err = m.queryTemplateListContext(ctx, templateListSelect+where+" AND id IN ("+marks+") ORDER BY FIELD(id,"+marks+")", args...)
	return out, err
}

// FavoriteTemplates reads just one page, using the list scanner to strip
// legacy prompts. The caller rechecks square visibility on each returned row.
func (m *TemplateModel) FavoriteTemplates(ctx context.Context, ids []int64) ([]*Template, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	query := templateListSelect + " WHERE id IN (" + sqlPlaceholders(len(ids)) + ")"
	args := int64SQLArgs(ids)
	// The MySQL page route caps a page at 50 references. Other drivers may
	// implement only direct queries. Never retain unbounded caller-supplied shapes.
	if _, native := m.DB.Driver().(*mysql.MySQLDriver); native && len(ids) <= 50 {
		rows, err := m.squareRows(ctx, m.DB, query, args...)
		if err != nil {
			return nil, err
		}
		return scanTemplateList(rows, nil)
	}
	return m.queryTemplateListContext(ctx, query, args...)
}

// A missing profile is distinct from a missing account. Start from the
// requested IDs and retain both left joins, including legacy flag guards.
type SquareCreator struct {
	Profile  UserProfile
	Fallback string
}

func (m *UserProfileModel) SquareCreators(ctx context.Context, ids []int64) (map[int64]SquareCreator, error) {
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := m.squareRows(ctx, m.DB, `SELECT j.id, COALESCE(p.nickname,''), COALESCE(p.avatar,''), COALESCE(p.service_title,''), u.username
 FROM JSON_TABLE(?, '$[*]' COLUMNS (id BIGINT PATH '$' ERROR ON ERROR)) j
 LEFT JOIN user_profiles p ON p.user_id=j.id AND p.service_enabled IN (0,1)
 AND p.has_password IN (0,1) AND p.enterprise_wechat_verified IN (0,1) AND p.designer_visible IN (0,1)
 LEFT JOIN users u ON u.id=j.id AND u.password IS NOT NULL`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := make(map[int64]SquareCreator, len(ids))
	var c SquareCreator
	var username sql.NullString
	for rows.Next() {
		p := &c.Profile
		if err := rows.Scan(&p.UserID, &p.Nickname, &p.Avatar, &p.ServiceTitle, &username); err != nil {
			return nil, err
		}
		c.Fallback = strings.TrimSpace(username.String)
		result[p.UserID] = c
	}
	return result, rows.Err()
}
