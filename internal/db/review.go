package db

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"gtd/internal/model"
)

// 週次レビューの実施記録とトリガーリスト

// reviewResumeWindow は未完了のレビューを「続き」として再開する期間です（それより古ければ新しく始める）
const reviewResumeWindow = 48 * time.Hour

// reviewKeepCompletedWindow は完了したレビューを、新しいレビューを始めずにそのまま表示し続ける期間です
// （完了直後にサマリーや各ステップを見返しても、新しいレビューが始まらないようにする）
const reviewKeepCompletedWindow = 6 * time.Hour

// defaultTriggerPrompts は trigger_prompts テーブルを作成したときに入れる既定のトリガーリストです
var defaultTriggerPrompts = []model.TriggerPrompt{
	{Category: "仕事", Text: "進行中・着手予定の案件で、まだ書き出していないことは？"},
	{Category: "仕事", Text: "誰かに約束したこと（「やっておきます」「確認します」）は？"},
	{Category: "仕事", Text: "返事・回答・成果物を待っている相手は？"},
	{Category: "仕事", Text: "会議や打ち合わせで出た宿題は？"},
	{Category: "仕事", Text: "書くべき報告・資料・メールは？"},
	{Category: "仕事", Text: "上司・同僚・部下と話しておきたいことは？"},
	{Category: "仕事", Text: "期限や締め切りが近づいているものは？"},
	{Category: "仕事", Text: "申請・経費・手続きで残っているものは？"},
	{Category: "仕事", Text: "改善したい仕組み・ツール・やり方は？"},
	{Category: "仕事", Text: "身につけたいスキル・調べておきたいことは？"},
	{Category: "個人", Text: "家族・友人との約束や予定は？"},
	{Category: "個人", Text: "支払い・振込・お金の手続きは？"},
	{Category: "個人", Text: "健康・通院・運動で気になっていることは？"},
	{Category: "個人", Text: "家・車・持ち物の修理や手入れは？"},
	{Category: "個人", Text: "買う必要があるものは？"},
	{Category: "個人", Text: "連絡・お礼・お祝いをしたい相手は？"},
	{Category: "個人", Text: "役所・保険・契約の手続きは？"},
	{Category: "個人", Text: "趣味・旅行・やってみたいことは？"},
	{Category: "個人", Text: "片付けたい場所・捨てたいものは？"},
	{Category: "個人", Text: "なんとなく気にかかっている「あれ」は？"},
}

// migrateReviewTables はレビュー用のテーブルを作成します。
// トリガーリストはテーブルを新しく作ったときだけ既定の項目を入れる（ユーザーが消した項目を戻さないため）。
func migrateReviewTables(database *sql.DB) error {
	if _, err := database.Exec(`
		CREATE TABLE IF NOT EXISTS reviews (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			started_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			completed_at DATETIME,
			inbox_at_start INTEGER NOT NULL DEFAULT 0
		);
	`); err != nil {
		return err
	}

	var exists int
	if err := database.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'trigger_prompts'`).Scan(&exists); err != nil {
		return err
	}
	if exists > 0 {
		return nil
	}

	tx, err := database.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`
		CREATE TABLE trigger_prompts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			category TEXT NOT NULL DEFAULT '',
			text TEXT NOT NULL,
			sort_order INTEGER NOT NULL DEFAULT 0
		);
	`); err != nil {
		return err
	}
	for i, p := range defaultTriggerPrompts {
		if _, err := tx.Exec(`INSERT INTO trigger_prompts (category, text, sort_order) VALUES (?, ?, ?)`, p.Category, p.Text, i+1); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func scanReview(row interface{ Scan(...any) error }) (*model.Review, error) {
	var r model.Review
	var completed sql.NullTime
	if err := row.Scan(&r.ID, &r.StartedAt, &completed, &r.InboxAtStart); err != nil {
		return nil, err
	}
	if completed.Valid {
		r.CompletedAt = &completed.Time
	}
	return &r, nil
}

// GetReviewByID は指定したレビューを返します
func GetReviewByID(database *sql.DB, id int64) (*model.Review, error) {
	return scanReview(database.QueryRow(`SELECT id, started_at, completed_at, inbox_at_start FROM reviews WHERE id = ?`, id))
}

// GetCurrentReview は表示中とみなすレビューを返します。なければ nil です。
//   - 未完了で、開始から reviewResumeWindow 以内のもの
//   - 完了から reviewKeepCompletedWindow 以内のもの
func GetCurrentReview(database *sql.DB, now time.Time) (*model.Review, error) {
	r, err := scanReview(database.QueryRow(`SELECT id, started_at, completed_at, inbox_at_start FROM reviews ORDER BY id DESC LIMIT 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if r.CompletedAt == nil {
		if now.Sub(r.StartedAt) <= reviewResumeWindow {
			return r, nil
		}
		return nil, nil
	}
	if now.Sub(*r.CompletedAt) <= reviewKeepCompletedWindow {
		return r, nil
	}
	return nil, nil
}

// GetOrStartReview は表示中のレビュー（GetCurrentReview）を返し、なければ新しく始めます
func GetOrStartReview(database *sql.DB) (*model.Review, error) {
	r, err := GetCurrentReview(database, time.Now())
	if err != nil || r != nil {
		return r, err
	}
	return StartReview(database)
}

// StartReview は新しいレビューを始めます（開始時点の Inbox 件数を記録する）
func StartReview(database *sql.DB) (*model.Review, error) {
	res, err := database.Exec(`
		INSERT INTO reviews (started_at, inbox_at_start)
		VALUES (CURRENT_TIMESTAMP, (SELECT COUNT(*) FROM items WHERE status = 'inbox'))
	`)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return GetReviewByID(database, id)
}

// CompleteReview はレビューの完了を記録します（完了済みなら最初の完了日時を保つ）
func CompleteReview(database *sql.DB, id int64) error {
	_, err := database.Exec(`UPDATE reviews SET completed_at = COALESCE(completed_at, CURRENT_TIMESTAMP) WHERE id = ?`, id)
	return err
}

// GetLastCompletedReview は最後に完了したレビューを返します。なければ nil です。
func GetLastCompletedReview(database *sql.DB) (*model.Review, error) {
	r, err := scanReview(database.QueryRow(`
		SELECT id, started_at, completed_at, inbox_at_start FROM reviews
		WHERE completed_at IS NOT NULL
		ORDER BY completed_at DESC, id DESC LIMIT 1
	`))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return r, err
}

// GetReviewStats はレビュー完了サマリーの集計を返します。
// 完了数は前回のレビューの完了以降（前回がなければレビュー開始の 7 日前から）を数えます。
func GetReviewStats(database *sql.DB, review *model.Review) (model.ReviewStats, error) {
	stats := model.ReviewStats{InboxAtStart: review.InboxAtStart}

	// MAX() だと列の型情報が落ちるため、並べ替えて 1 件取る
	var prev sql.NullTime
	err := database.QueryRow(`
		SELECT completed_at FROM reviews
		WHERE completed_at IS NOT NULL AND id != ? AND id < ?
		ORDER BY completed_at DESC LIMIT 1
	`, review.ID, review.ID).Scan(&prev)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return stats, err
	}
	since := review.StartedAt.AddDate(0, 0, -7)
	if prev.Valid {
		since = prev.Time
		stats.HasPrevious = true
	}
	stats.Since = since

	queries := []struct {
		dst   *int
		query string
		args  []any
	}{
		{&stats.Completed, `SELECT COUNT(*) FROM items WHERE status = 'done' AND completed_at >= ?`, []any{since.UTC().Format(sqliteTimeLayout)}},
		{&stats.InboxRemaining, `SELECT COUNT(*) FROM items WHERE status = 'inbox'`, nil},
		{&stats.ItemsAdded, `SELECT COUNT(*) FROM items WHERE created_at >= (SELECT started_at FROM reviews WHERE id = ?)`, []any{review.ID}},
		{&stats.ActionsAdded, `SELECT COUNT(*) FROM items WHERE created_at >= (SELECT started_at FROM reviews WHERE id = ?) AND (status = 'next' OR (status = 'done' AND prev_status = 'next'))`, []any{review.ID}},
		{&stats.ProjectsTotal, `SELECT COUNT(*) FROM projects WHERE status = 'active'`, nil},
		{&stats.ProjectsReviewed, `SELECT COUNT(*) FROM projects WHERE status = 'active' AND last_reviewed_at >= (SELECT started_at FROM reviews WHERE id = ?)`, []any{review.ID}},
		{&stats.ItemsReviewed, `SELECT COUNT(*) FROM items WHERE last_reviewed_at >= (SELECT started_at FROM reviews WHERE id = ?)`, []any{review.ID}},
	}
	for _, q := range queries {
		if err := database.QueryRow(q.query, q.args...).Scan(q.dst); err != nil {
			return stats, err
		}
	}
	return stats, nil
}

// sqliteTimeLayout は CURRENT_TIMESTAMP（UTC）と同じ書式です。日時の列と文字列で比較するときに使う
const sqliteTimeLayout = "2006-01-02 15:04:05"

// GetCapturedSince はレビュー開始以降に作成したアイテムを新しい順に返します（洗い出しで捕捉したものの確認用）
func GetCapturedSince(database *sql.DB, reviewID int64, limit int) ([]model.Item, error) {
	rows, err := database.Query(`
		SELECT id, title, status FROM items
		WHERE created_at >= (SELECT started_at FROM reviews WHERE id = ?)
		ORDER BY id DESC LIMIT ?
	`, reviewID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []model.Item
	for rows.Next() {
		var it model.Item
		if err := rows.Scan(&it.ID, &it.Title, &it.Status); err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

// GetSomedayItemsForReview は Someday のアイテムを返します。
// all が false なら、7 日以上見直していないもの（未点検を含む）だけを返します。
func GetSomedayItemsForReview(database *sql.DB, all bool) ([]model.Item, error) {
	items, err := GetItems(database, model.ItemFilter{View: "someday"})
	if err != nil || all {
		return items, err
	}
	cutoff := time.Now().AddDate(0, 0, -7)
	var stale []model.Item
	for _, it := range items {
		if it.LastReviewedAt == nil || !it.LastReviewedAt.After(cutoff) {
			stale = append(stale, it)
		}
	}
	return stale, nil
}

// GetProjectReviewDetail はプロジェクト点検用に、プロジェクトの中身を区分けして返します
func GetProjectReviewDetail(database *sql.DB, id int64, now time.Time) (*model.ProjectReviewDetail, error) {
	p, err := GetProjectByID(database, id)
	if err != nil {
		return nil, err
	}
	items, err := GetItems(database, model.ItemFilter{View: "project", ProjectID: &id})
	if err != nil {
		return nil, err
	}

	d := &model.ProjectReviewDetail{Project: *p}
	recentCutoff := now.AddDate(0, 0, -model.ProjectReviewRecentDays)
	step := 0
	for _, it := range items {
		if p.IsSequential() && (it.Status == "next" || it.Status == "waiting") {
			step++
			it.StepNo = step
		}
		switch it.Status {
		case "inbox":
			d.Inbox = append(d.Inbox, it)
		case "next":
			switch {
			case it.IsBlocked:
				d.Blocked = append(d.Blocked, it)
			case it.IsDeferred():
				d.Deferred = append(d.Deferred, it)
			default:
				d.Available = append(d.Available, it)
			}
		case "waiting":
			d.Waiting = append(d.Waiting, it)
		case "someday":
			d.Someday = append(d.Someday, it)
		case "reference":
			d.ReferenceCount++
		case "done":
			if it.CompletedAt != nil && it.CompletedAt.After(recentCutoff) {
				d.RecentDone = append(d.RecentDone, it)
			}
		}
	}
	// 最近の完了は新しい順に、上限件数まで
	sortItemsByCompletedDesc(d.RecentDone)
	if len(d.RecentDone) > model.ProjectReviewRecentLimit {
		d.RecentDoneMore = len(d.RecentDone) - model.ProjectReviewRecentLimit
		d.RecentDone = d.RecentDone[:model.ProjectReviewRecentLimit]
	}
	return d, nil
}

func sortItemsByCompletedDesc(items []model.Item) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && items[j].CompletedAt.After(*items[j-1].CompletedAt); j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}

// GetReviewProjectQueue はプロジェクト点検の順番に並べたアクティブプロジェクトを返します。
// 停滞（Next も Waiting もない）→ Waiting だけ → その他 の順で、同じ区分の中は名前順です。
func GetReviewProjectQueue(database *sql.DB) ([]model.Project, error) {
	projects, err := GetProjects(database, "active")
	if err != nil {
		return nil, err
	}
	rank := func(p model.Project) int {
		switch {
		case p.IsStalled():
			return 0
		case p.IsWaitingOnly():
			return 1
		default:
			return 2
		}
	}
	// GetProjects は名前順なので、安定ソートで区分ごとにまとめる
	for i := 1; i < len(projects); i++ {
		for j := i; j > 0 && rank(projects[j]) < rank(projects[j-1]); j-- {
			projects[j], projects[j-1] = projects[j-1], projects[j]
		}
	}
	return projects, nil
}

// Trigger prompts

// GetTriggerPrompts はトリガーリストをカテゴリの登場順・並び順で返します
func GetTriggerPrompts(database *sql.DB) ([]model.TriggerPrompt, error) {
	rows, err := database.Query(`
		SELECT t.id, t.category, t.text, t.sort_order
		FROM trigger_prompts t
		ORDER BY (SELECT MIN(u.sort_order) FROM trigger_prompts u WHERE u.category = t.category), t.sort_order, t.id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var prompts []model.TriggerPrompt
	for rows.Next() {
		var p model.TriggerPrompt
		if err := rows.Scan(&p.ID, &p.Category, &p.Text, &p.SortOrder); err != nil {
			return nil, err
		}
		prompts = append(prompts, p)
	}
	return prompts, rows.Err()
}

// CreateTriggerPrompt はトリガーを末尾に追加します
func CreateTriggerPrompt(database *sql.DB, category, text string) (int64, error) {
	category = strings.TrimSpace(category)
	text = strings.TrimSpace(text)
	if text == "" {
		return 0, errors.New("トリガーの文言を入力してください")
	}
	res, err := database.Exec(`
		INSERT INTO trigger_prompts (category, text, sort_order)
		VALUES (?, ?, (SELECT COALESCE(MAX(sort_order), 0) + 1 FROM trigger_prompts))
	`, category, text)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdateTriggerPrompt はトリガーの文言を変更します
func UpdateTriggerPrompt(database *sql.DB, id int64, text string) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return errors.New("トリガーの文言を入力してください")
	}
	_, err := database.Exec(`UPDATE trigger_prompts SET text = ? WHERE id = ?`, text, id)
	return err
}

// DeleteTriggerPrompt はトリガーを削除します
func DeleteTriggerPrompt(database *sql.DB, id int64) error {
	_, err := database.Exec(`DELETE FROM trigger_prompts WHERE id = ?`, id)
	return err
}

// MoveTriggerPrompt はトリガーを同じカテゴリ内で 1 つ上（dir = "up"）または下へ動かします
func MoveTriggerPrompt(database *sql.DB, id int64, dir string) error {
	prompts, err := GetTriggerPrompts(database)
	if err != nil {
		return err
	}
	idx := -1
	for i, p := range prompts {
		if p.ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return sql.ErrNoRows
	}
	other := idx + 1
	if dir == "up" {
		other = idx - 1
	}
	if other < 0 || other >= len(prompts) || prompts[other].Category != prompts[idx].Category {
		return nil // 端なので動かさない
	}
	a, b := prompts[idx], prompts[other]
	// 同じ sort_order の場合にも入れ替わるよう、位置（行番号）から振り直す
	tx, err := database.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, p := range prompts {
		order := i + 1
		switch p.ID {
		case a.ID:
			order = other + 1
		case b.ID:
			order = idx + 1
		}
		if _, err := tx.Exec(`UPDATE trigger_prompts SET sort_order = ? WHERE id = ?`, order, p.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}
