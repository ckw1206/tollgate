package repo

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type SpendRecord struct {
	// KeyID empty (key-less, e.g. playground) is stored as NULL and charges
	// the group only; Source marks the origin ("api" default, "playground").
	KeyID            string    `json:"key_id"`
	Source           string    `json:"source"`
	UserID           string    `json:"user_id"`
	GroupID          string    `json:"group_id"`
	ModelID          string    `json:"model_id"`
	ModelName        string    `json:"model_name"`
	Provider         string    `json:"provider"`
	InputTokens      int64     `json:"input_tokens"`
	OutputTokens     int64     `json:"output_tokens"`
	CacheReadTokens  int64     `json:"cache_read_tokens"`
	CacheWriteTokens int64     `json:"cache_write_tokens"`
	CostNanos        int64     `json:"cost_nanos"`
	LatencyMS        int64     `json:"latency_ms"`
	Status           string    `json:"status"`
	HTTPStatus       int       `json:"http_status"`
	ErrorMessage     string    `json:"error_message"`
	CreatedAt        time.Time `json:"created_at"`
}

type SpendLog struct {
	ID int64 `json:"id"`
	SpendRecord
	KeyAlias   string `json:"key_alias"`
	KeyPrefix  string `json:"key_prefix"`
	OwnerEmail string `json:"owner_email"`
}

type SpendFilter struct {
	UserID, GroupID, KeyID string
	From, To               time.Time
	GroupBy                string // hour | day | week | month | year | model | key | user | group | model,<granularity>
	// RecentSpend only: case-insensitive substrings of the owner's email, the key's
	// alias or prefix ("Playground"/"session" for key-less rows), and the model name.
	Owner, Key, Model string
}

type SpendRow struct {
	Bucket       string `json:"bucket"`
	Day          string `json:"day,omitempty"` // group_by=model,day only; Bucket is then the model
	Requests     int64  `json:"requests"`
	InputTokens  int64  `json:"input_tokens"`
	OutputTokens int64  `json:"output_tokens"`
	CostNanos    int64  `json:"cost_nanos"`
}

// serverTimezone loads the server's timezone from settings, falling back to
// UTC for unknown/invalid names (UpdateSettings validates, but the column can
// hold a name whose zone file is missing on this host — e.g. in a
// distroless image without tzdata — and an arithmetic panic in the spend
// path is not acceptable).
func serverTimezone(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil || name == "" {
		return time.UTC
	}
	return loc
}

// RecordSpend writes a batch of spend logs and bumps the key/group spend
// counters in one transaction, so logs and budgets never disagree. Every
// record is logged, but a key/group's spend_nanos only accrues the cost of the
// records that fall inside its current budget window (total/unlimited use the
// fixed epoch window, so every record counts).
//
// The counter UPDATE rolls the window inline when it is already due (the reset
// worker may not have run yet): the old counter is discarded, the new cost
// starts the fresh window, and budget_reset_at advances — spend in the gap
// between the window ending and the reset running is neither lost nor piled
// onto a stale counter (A3). Crossings are detected with effOld = 0 for a
// rolled window, so a first write into a fresh window still fires 80%/100% in
// the gap. ResetBudgets remains defense-in-depth and is a no-op after an
// inline roll.
func (s *Store) RecordSpend(ctx context.Context, recs []SpendRecord) ([]BudgetCrossing, error) {
	if len(recs) == 0 {
		return nil, nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)

	// The settings row is locked first, so this batch and a settings save
	// serialize: a save (FOR UPDATE, see UpdateSettings) waits for batches in
	// flight, and a batch that starts during a save sees the new zone and the
	// rescheduled windows. Both take the settings row before any key or group
	// row, so the two never deadlock. FOR NO KEY UPDATE, not FOR SHARE: with a
	// global cap (#31) the batch later UPDATEs this row, and two batches each
	// holding a share lock would deadlock upgrading it.
	var tz string
	var global Limits // the server-wide cap (#31), read under the same lock
	if err := tx.QueryRow(ctx, `SELECT timezone, `+globalCols+` FROM server_settings WHERE id=1 FOR NO KEY UPDATE`).
		Scan(&tz, &global.BudgetType, &global.BudgetNanos, &global.SpendNanos, &global.BudgetResetAt); err != nil {
		return nil, err
	}
	loc := serverTimezone(tz)

	rows := make([][]any, len(recs))
	keySet, groupSet := map[string]bool{}, map[string]bool{}
	for i, r := range recs {
		var keyID, errMsg any
		if r.KeyID != "" {
			keyID = r.KeyID
			keySet[r.KeyID] = true
		}
		if r.ErrorMessage != "" {
			errMsg = r.ErrorMessage
		}
		source := r.Source
		if source == "" {
			source = "api"
		}
		rows[i] = []any{keyID, r.UserID, r.GroupID, r.ModelID, r.ModelName, r.Provider,
			r.InputTokens, r.OutputTokens, r.CacheReadTokens, r.CacheWriteTokens, r.CostNanos,
			r.LatencyMS, r.Status, r.HTTPStatus, errMsg, r.CreatedAt, source}
		groupSet[r.GroupID] = true
	}

	keyLims, keyLabels, err := budgetWindows(ctx, tx, "api_keys", idsFromSet(keySet))
	if err != nil {
		return nil, err
	}
	groupLims, groupLabels, err := budgetWindows(ctx, tx, "groups", idsFromSet(groupSet))
	if err != nil {
		return nil, err
	}

	now := time.Now()
	keyCost := inWindowCosts(recs, keyLims, func(r SpendRecord) string { return r.KeyID }, now, loc)
	groupCost := inWindowCosts(recs, groupLims, func(r SpendRecord) string { return r.GroupID }, now, loc)

	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"spend_logs"}, []string{
		"key_id", "user_id", "group_id", "model_id", "model_name", "provider",
		"input_tokens", "output_tokens", "cache_read_tokens", "cache_write_tokens", "cost_nanos",
		"latency_ms", "status", "http_status", "error_message", "created_at", "source"}, pgx.CopyFromRows(rows)); err != nil {
		return nil, fmt.Errorf("copy spend_logs: %w", err)
	}
	if err := rollupHourly(ctx, tx, recs); err != nil {
		return nil, err
	}
	keyRolled, err := rollSpend(ctx, tx, "api_keys", keyLims, keyCost, now)
	if err != nil {
		return nil, err
	}
	groupRolled, err := rollSpend(ctx, tx, "groups", groupLims, groupCost, now)
	if err != nil {
		return nil, err
	}
	// The server-wide cap (#31): every record is global spend. Skipped while
	// unlimited, so the settings row isn't written on every batch for nothing;
	// SetGlobalBudget counts the window's logs when a cap is switched on.
	var globalLims map[string]Limits
	var globalCost map[string]int64
	var globalRolled map[string]time.Time
	if global.isWindowed() {
		globalLims = map[string]Limits{GlobalID: global}
		globalCost = inWindowCosts(recs, globalLims, func(SpendRecord) string { return GlobalID }, now, loc)
		if globalRolled, err = rollSpend(ctx, tx, "server_settings", globalLims, globalCost, now); err != nil {
			return nil, err
		}
	}

	// Crossing detection runs after the counter UPDATEs, before commit, using
	// the in-window costs fetched above. For a window this batch just rolled
	// inline, effOld is 0 (reset_at in the past) and the batch cost IS the
	// fresh window's spend, so effNew is the post-roll counter value.
	crossings, err := s.detectCrossings(ctx, tx, "api_keys", "key", keyLims, keyLabels, keyCost, now, loc, keyRolled)
	if err != nil {
		return nil, err
	}
	gx, err := s.detectCrossings(ctx, tx, "groups", "group", groupLims, groupLabels, groupCost, now, loc, groupRolled)
	if err != nil {
		return nil, err
	}
	crossings = append(crossings, gx...)
	sx, err := s.detectCrossings(ctx, tx, "server_settings", "global", globalLims, map[string]string{GlobalID: "global"}, globalCost, now, loc, globalRolled)
	if err != nil {
		return nil, err
	}
	crossings = append(crossings, sx...)

	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return crossings, nil
}

// rollupHourly adds the batch to spend_hourly (#26) in the caller's
// transaction, so the rollup and spend_logs never disagree. Records are
// summed per (UTC hour, key, user, group, model) first: one upsert per bucket,
// and no statement touches the same row twice. Go's Truncate(time.Hour) works
// on absolute time, so it matches date_trunc('hour', ..., 'UTC').
func rollupHourly(ctx context.Context, tx pgx.Tx, recs []SpendRecord) error {
	type bucket struct {
		hour                    time.Time
		key, user, group, model string
	}
	type totals struct{ n, in, out, cr, cw, cost int64 }
	sums := map[bucket]*totals{}
	var order []bucket
	for _, r := range recs {
		b := bucket{r.CreatedAt.UTC().Truncate(time.Hour), r.KeyID, r.UserID, r.GroupID, r.ModelName}
		t := sums[b]
		if t == nil {
			t = &totals{}
			sums[b] = t
			order = append(order, b)
		}
		t.n++
		t.in += r.InputTokens
		t.out += r.OutputTokens
		t.cr += r.CacheReadTokens
		t.cw += r.CacheWriteTokens
		t.cost += r.CostNanos
	}
	batch := &pgx.Batch{}
	for _, b := range order {
		t := sums[b]
		var keyID any
		if b.key != "" {
			keyID = b.key
		}
		batch.Queue(`
			INSERT INTO spend_hourly (hour_start, key_id, user_id, group_id, model_name, requests,
				input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_nanos)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
			ON CONFLICT ON CONSTRAINT spend_hourly_bucket DO UPDATE SET
				requests = spend_hourly.requests + EXCLUDED.requests,
				input_tokens = spend_hourly.input_tokens + EXCLUDED.input_tokens,
				output_tokens = spend_hourly.output_tokens + EXCLUDED.output_tokens,
				cache_read_tokens = spend_hourly.cache_read_tokens + EXCLUDED.cache_read_tokens,
				cache_write_tokens = spend_hourly.cache_write_tokens + EXCLUDED.cache_write_tokens,
				cost_nanos = spend_hourly.cost_nanos + EXCLUDED.cost_nanos`,
			b.hour, keyID, b.user, b.group, b.model, t.n, t.in, t.out, t.cr, t.cw, t.cost)
	}
	// One round trip for the whole batch; Close reports the first failure.
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("upsert spend_hourly: %w", err)
	}
	return nil
}

// rollSpend adds each scope's in-window cost to its spend counter, rolling
// the window inline when it is due (A3): a windowed budget past its reset
// instant starts a fresh window at zero and reschedules budget_reset_at, so
// the gap before the reset worker runs neither erases this spend (the stale
// counter is discarded) nor lets it pile onto the old window's counter.
// Non-windowed budgets and budgets that are not yet due just accumulate.
// Runs in the caller's transaction, so the spend_logs insert and the counter
// update commit or roll back together. Returns, for every scope that was due
// before this write, the fresh window's budget_reset_at (the window identity
// crossing detection must use).
func rollSpend(ctx context.Context, tx pgx.Tx, table string, lims map[string]Limits, costs map[string]int64, now time.Time) (map[string]time.Time, error) {
	rolled := map[string]time.Time{}
	lastUsed := ""
	if table == "api_keys" {
		lastUsed = "last_used_at = now(),"
	}
	for id, l := range lims {
		var newReset *time.Time
		err := tx.QueryRow(ctx,
			`UPDATE `+table+` SET `+lastUsed+`
			 spend_nanos = CASE WHEN budget_type IN ('daily','monthly') AND budget_reset_at <= now()
				 THEN $2 ELSE spend_nanos + $2 END,
			 budget_reset_at = CASE WHEN budget_type IN ('daily','monthly') AND budget_reset_at <= now()
				 THEN next_budget_reset(budget_type) ELSE budget_reset_at END
			 WHERE id = $1
			 RETURNING budget_reset_at`, id, costs[id]).Scan(&newReset)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				continue // the row vanished between budgetWindows and here; nothing to charge
			}
			return nil, err
		}
		// Rolled iff the row was due before this write — the same condition
		// the SQL CASE applies — and the RETURNING value is then the fresh
		// window's reset instant. (RETURNING reflects post-update values, so
		// the due-ness must be judged against the pre-batch limits.)
		if l.isWindowed() && l.BudgetResetAt != nil && !now.Before(*l.BudgetResetAt) && newReset != nil {
			rolled[id] = *newReset
		}
	}
	return rolled, nil
}

// detectCrossings fires a one-shot BudgetCrossing for each scope whose
// effective spend crosses the 80% or 100% threshold in its current window.
// effOld is the pre-batch effective spend (0 for an expired-but-not-yet-reset
// window — the inline roll discards the stale counter in this same
// transaction, so the fresh window's spend starts at exactly this batch's
// cost); effNew is effOld plus this batch's in-window cost. Scopes with no cap
// and unlimited budgets are skipped; total budgets use the fixed epoch window
// identity so their one-shot marker works (A4). The marker UPDATE is atomic:
// a threshold fires only if the stored notify window differs from this
// window's start OR the stored pct is below the threshold, so each threshold
// fires once per window.
//
// The marker's window identity is the window the scope is IN right now: the
// expired-window start (the fresh window began at the reset that just passed)
// for a write that rolled the window inline, the active window's start
// otherwise. This equals what a later write in the fresh window derives once
// the stored counter has rolled, for the standard short gap the reset worker
// is expected to cover.
func (s *Store) detectCrossings(ctx context.Context, tx pgx.Tx, table, scope string,
	lims map[string]Limits, labels map[string]string, costs map[string]int64, now time.Time, loc *time.Location, rolled map[string]time.Time) ([]BudgetCrossing, error) {
	var out []BudgetCrossing
	for id, lim := range lims {
		ws := lim.WindowStart(now, loc)
		if ws == nil || lim.BudgetNanos <= 0 || lim.BudgetType == "unlimited" {
			continue // no window identity, no cap, or no threshold: never crosses
		}
		effOld := lim.EffectiveSpend(now)
		effNew := effOld + costs[id]
		resetAt := lim.BudgetResetAt
		if r, ok := rolled[id]; ok {
			resetAt = &r // report the fresh window's reset instant, not the one that just passed
		}
		for _, t := range []int64{80, 100} {
			thr := t * lim.BudgetNanos / 100
			if thr <= 0 || effOld >= thr || effNew < thr {
				continue
			}
			// The WHERE guard below stays as-is. pct is stored per-window: when
			// this write re-arms a brand-new window (the stored window start
			// differs from $2), reset pct to the current threshold $t so it
			// starts fresh; within the same window keep the monotonic GREATEST
			// so 80 then 100 still both fire and never regress. Without this,
			// a chronically-maxed key stuck at pct 100 in window A would re-arm
			// at 80% in window B but leave pct at 100, making the 100% guard
			// (window IS DISTINCT FROM ws OR pct < 100) false — dropping the
			// next window's 100% (#24).
			tag, err := tx.Exec(ctx,
				`UPDATE `+table+` SET budget_notified_window = $2, budget_notified_pct =
					CASE WHEN budget_notified_window IS DISTINCT FROM $2 THEN $3
						ELSE GREATEST(budget_notified_pct, $3) END
				 WHERE id = $1 AND (budget_notified_window IS DISTINCT FROM $2 OR budget_notified_pct < $3)`,
				id, ws, int16(t))
			if err != nil {
				return nil, err
			}
			if tag.RowsAffected() == 1 {
				out = append(out, BudgetCrossing{
					Scope:         scope,
					ID:            id,
					Label:         labels[id],
					Threshold:     int(t),
					SpendNanos:    effNew,
					BudgetNanos:   lim.BudgetNanos,
					BudgetType:    lim.BudgetType,
					BudgetResetAt: resetAt,
				})
			}
		}
	}
	return out, nil
}

// budgetWindows fetches the window fields and human label for the given ids
// from table (api_keys or groups). One query per scope type; these tables are
// small. The label (alias for keys, name for groups) is returned alongside so
// crossing reports can name the scope without exposing a raw key/hash.
func budgetWindows(ctx context.Context, q pgx.Tx, table string, ids []string) (map[string]Limits, map[string]string, error) {
	if len(ids) == 0 {
		return nil, nil, nil
	}
	labelCol := "name"
	if table == "api_keys" {
		labelCol = "alias"
	}
	rows, err := q.Query(ctx,
		`SELECT id, `+labelCol+`, budget_type, budget_nanos, spend_nanos, budget_reset_at FROM `+table+
			` WHERE id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out := make(map[string]Limits, len(ids))
	labels := make(map[string]string, len(ids))
	for rows.Next() {
		var id, label string
		var l Limits
		if err := rows.Scan(&id, &label, &l.BudgetType, &l.BudgetNanos, &l.SpendNanos, &l.BudgetResetAt); err != nil {
			return nil, nil, err
		}
		out[id] = l
		labels[id] = label
	}
	return out, labels, rows.Err()
}

// inWindowCosts returns each scope id's in-window cost. Every distinct id in
// recs is present (value 0 if all its records are out of window), so callers
// still touch last_used_at for a key/group that saw only stale records. A
// record counts when its scope has no window (nil BudgetResetAt on a windowed
// type) or its CreatedAt is at/after the window start — the epoch sentinel
// for total/unlimited admits every record.
func inWindowCosts(recs []SpendRecord, lims map[string]Limits, scope func(SpendRecord) string, now time.Time, loc *time.Location) map[string]int64 {
	out := map[string]int64{}
	for _, r := range recs {
		id := scope(r)
		if _, ok := out[id]; !ok {
			out[id] = 0
		}
		ws := lims[id].WindowStart(now, loc)
		if ws == nil || !r.CreatedAt.Before(*ws) {
			out[id] += r.CostNanos
		}
	}
	return out
}

// idsFromSet converts an id set to a slice for a query argument.
func idsFromSet(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	return out
}

// ResetBudgets zeroes every daily/monthly window that's due and schedules the next one.
// It does NOT touch the one-shot notify marker: the marker keys on the window start
// (see detectCrossings), which advances by one period when the reset runs, so its
// IS DISTINCT FROM guard re-arms naturally for the new window. Clearing the marker
// here would open a double-notify: a late reset that zeroes spend and clears the
// marker would let the same window's threshold fire a second time (#24).
//
// After RecordSpend's inline roll (A3) the window is already advanced and its
// counter fresh, so this is a no-op for those rows — defense-in-depth for
// scopes that saw no writes since their window expired.
func (s *Store) ResetBudgets(ctx context.Context) (int64, error) {
	var total int64
	for _, table := range []string{"api_keys", "groups", "server_settings"} {
		tag, err := s.pool.Exec(ctx, `UPDATE `+table+` SET spend_nanos = 0, budget_reset_at = next_budget_reset(budget_type)
			WHERE budget_type IN ('daily','monthly') AND budget_reset_at <= now()`)
		if err != nil {
			return total, err
		}
		total += tag.RowsAffected()
	}
	return total, nil
}

func (s *Store) DeleteSpendBefore(ctx context.Context, t time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM spend_logs WHERE created_at < $1`, t)
	return tag.RowsAffected(), err
}

// GateStats is the aggregate behind GET /console/api/v1/gate:
//   - ProvidersTotal counts the distinct providers of the enabled models; a
//     provider is down when it made >= 3 requests in the past 5 minutes and
//     all of its latest three have http_status >= 500 (ProvidersUp = total - down).
//   - RPM counts every user's requests in the past 60 seconds.
//   - P50MS is the median latency_ms over the past 15 minutes, restricted to
//     the caller's own rows unless userID is "" (spend:read_all); nil when the
//     window has no rows.
type GateStats struct {
	ProvidersUp    int
	ProvidersTotal int
	RPM            int64
	P50MS          *int64
}

func (s *Store) GateStats(ctx context.Context, userID string) (*GateStats, error) {
	var g GateStats
	err := s.pool.QueryRow(ctx, `
		WITH enabled AS (SELECT DISTINCT provider FROM models WHERE enabled),
		recent AS (
			SELECT provider,
			       count(*) AS cnt,
			       count(*) FILTER (WHERE rn <= 3 AND http_status >= 500) AS last3_bad
			FROM (
				SELECT provider, http_status,
				       row_number() OVER (PARTITION BY provider ORDER BY created_at DESC, id DESC) AS rn
				FROM spend_logs
				WHERE created_at >= now() - interval '5 minutes'
			) r
			GROUP BY provider
		)
		SELECT count(*), count(*) - count(*) FILTER (WHERE c.cnt >= 3 AND c.last3_bad = 3)
		FROM enabled e
		LEFT JOIN recent c ON c.provider = e.provider::text`).Scan(&g.ProvidersTotal, &g.ProvidersUp)
	if err != nil {
		return nil, err
	}
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM spend_logs WHERE created_at >= now() - interval '1 minute'`).Scan(&g.RPM); err != nil {
		return nil, err
	}
	if err := s.pool.QueryRow(ctx, `
		SELECT round(percentile_cont(0.5) WITHIN GROUP (ORDER BY latency_ms))::bigint
		FROM spend_logs
		WHERE created_at >= now() - interval '15 minutes' AND ($1 = '' OR user_id::text = $1)`,
		userID).Scan(&g.P50MS); err != nil {
		return nil, err
	}
	return &g, nil
}

// spendScope is the caller's user/group/key filter ($3-$5), shared by
// spend_logs and spend_hourly (same column names).
const spendScope = `($3 = '' OR user_id::text = $3) AND ($4 = '' OR group_id::text = $4) AND ($5 = '' OR key_id::text = $5)`

const spendWhere = `WHERE created_at >= $1 AND created_at < $2 AND ` + spendScope

// spendDay buckets by calendar day in the server timezone.
const spendDay = `to_char(created_at AT TIME ZONE (SELECT timezone FROM server_settings WHERE id=1), 'YYYY-MM-DD')`

// spendHour buckets by hour in the server timezone (label: YYYY-MM-DDTHH, 24h).
// HH24, not HH — Postgres 'HH' is a 12-hour clock and would wrap 17:05 to 05,
// breaking both the C1 24-hour label and lexicographic sort order.
const spendHour = `to_char(created_at AT TIME ZONE (SELECT timezone FROM server_settings WHERE id=1), 'YYYY-MM-DD"T"HH24')`

// spendWeek buckets by ISO week in the server timezone (label: IYYY-Www, e.g. 2026-W42).
const spendWeek = `to_char(created_at AT TIME ZONE (SELECT timezone FROM server_settings WHERE id=1), 'IYYY-"W"IW')`

// spendMonth buckets by month in the server timezone (label: YYYY-MM).
const spendMonth = `to_char(created_at AT TIME ZONE (SELECT timezone FROM server_settings WHERE id=1), 'YYYY-MM')`

// spendYear buckets by year in the server timezone (label: YYYY).
const spendYear = `to_char(created_at AT TIME ZONE (SELECT timezone FROM server_settings WHERE id=1), 'YYYY')`

var ErrGroupBy = errors.New("group_by must be hour, day, week, month, year, model, key, user, group, or model,<hour|day|week|month|year>")

func (s *Store) QuerySpend(ctx context.Context, f SpendFilter) ([]SpendRow, error) {
	bucket := map[string]string{
		"hour":        spendHour,
		"day":         spendDay,
		"week":        spendWeek,
		"month":       spendMonth,
		"year":        spendYear,
		"model":       `model_name`,
		"model,day":   `model_name`,
		"model,hour":  `model_name`,
		"model,week":  `model_name`,
		"model,month": `model_name`,
		"model,year":  `model_name`,
		"key":         `COALESCE(key_id::text,'playground')`,
		"user":        `user_id::text`,
		"group":       `group_id::text`,
	}[f.GroupBy]
	if bucket == "" {
		return nil, ErrGroupBy
	}
	// model,<granularity> pairs the model (Bucket) with a time sub-bucket (Day);
	// the label format follows the granularity — the same mechanism as model,day.
	day := `''`
	switch f.GroupBy {
	case "model,day":
		day = spendDay
	case "model,hour":
		day = spendHour
	case "model,week":
		day = spendWeek
	case "model,month":
		day = spendMonth
	case "model,year":
		day = spendYear
	}
	// Logs where they are complete, the hourly rollup before that (#26). The
	// split h is the hour after the oldest retained log: spend_logs is pruned
	// strictly by age, so every log at or after h is still there, and the
	// rollup holds every hour before h in full (the pruned and the retained
	// part of the oldest hour alike). The two sides are disjoint: logs from
	// max(from, h), rollup hours that start in [from, min(to, h)). A rollup
	// hour is counted whole, so it is exact when from and to are on an hour
	// boundary or to is in the future (the current hour holds nothing after
	// now). Console ranges are, in whole-hour zones; in :30/:45 zones the
	// rollup side is off by that offset at the range edges. Until logs are first pruned, h is the hour
	// after the first request ever, so recent ranges read logs only.
	hourly := func(expr string) string { return strings.ReplaceAll(expr, "created_at", "hour_start") }
	rows, err := s.pool.Query(ctx, `
		WITH h AS (SELECT COALESCE(date_trunc('hour', min(created_at), 'UTC') + interval '1 hour', 'infinity') AS t FROM spend_logs)
		SELECT b, d, sum(n)::bigint, sum(i)::bigint, sum(o)::bigint, sum(c)::bigint FROM (
			SELECT `+bucket+` AS b, `+day+` AS d, count(*) AS n,
				sum(input_tokens + cache_read_tokens + cache_write_tokens) AS i, sum(output_tokens) AS o, sum(cost_nanos) AS c
			FROM spend_logs, h WHERE created_at >= GREATEST($1, h.t) AND created_at < $2 AND `+spendScope+`
			GROUP BY b, d
			UNION ALL
			SELECT `+hourly(bucket)+`, `+hourly(day)+`, sum(requests),
				sum(input_tokens + cache_read_tokens + cache_write_tokens), sum(output_tokens), sum(cost_nanos)
			FROM spend_hourly, h WHERE hour_start >= $1 AND hour_start < LEAST($2, h.t) AND `+spendScope+`
			GROUP BY 1, 2
		) x GROUP BY b, d ORDER BY d, b`,
		f.From, f.To, f.UserID, f.GroupID, f.KeyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SpendRow
	for rows.Next() {
		var r SpendRow
		if err := rows.Scan(&r.Bucket, &r.Day, &r.Requests, &r.InputTokens, &r.OutputTokens, &r.CostNanos); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RecentSpend returns the newest logs in the filter, with the key's alias and prefix and the
// owner's email. Key-less (playground) rows show up as the "Playground" key with a "session"
// prefix. spend_logs is scoped in a subquery first, so spendWhere's columns stay unambiguous;
// the text filters apply to the joined columns, before the limit.
func (s *Store) RecentSpend(ctx context.Context, f SpendFilter, limit int) ([]SpendLog, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT l.id, l.key_id, l.user_id, l.group_id, l.model_id, l.model_name, l.provider, l.input_tokens, l.output_tokens,
			l.cache_read_tokens, l.cache_write_tokens, l.cost_nanos, l.latency_ms, l.status, l.http_status, COALESCE(l.error_message, ''), l.created_at, l.source,
			COALESCE(k.alias, 'Playground'), COALESCE(k.key_prefix, 'session'), u.email
		FROM (SELECT * FROM spend_logs `+spendWhere+`) l
		LEFT JOIN api_keys k ON k.id = l.key_id JOIN users u ON u.id = l.user_id
		WHERE strpos(lower(u.email), lower($7)) > 0 AND strpos(lower(l.model_name), lower($9)) > 0
			AND (strpos(lower(COALESCE(k.alias, 'Playground')), lower($8)) > 0 OR strpos(lower(COALESCE(k.key_prefix, 'session')), lower($8)) > 0)
		ORDER BY l.created_at DESC, l.id DESC LIMIT $6`,
		f.From, f.To, f.UserID, f.GroupID, f.KeyID, limit, f.Owner, f.Key, f.Model)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SpendLog
	for rows.Next() {
		var l SpendLog
		var keyID *string
		if err := rows.Scan(&l.ID, &keyID, &l.UserID, &l.GroupID, &l.ModelID, &l.ModelName, &l.Provider,
			&l.InputTokens, &l.OutputTokens, &l.CacheReadTokens, &l.CacheWriteTokens, &l.CostNanos,
			&l.LatencyMS, &l.Status, &l.HTTPStatus, &l.ErrorMessage, &l.CreatedAt, &l.Source, &l.KeyAlias, &l.KeyPrefix, &l.OwnerEmail); err != nil {
			return nil, err
		}
		if keyID != nil {
			l.KeyID = *keyID
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
