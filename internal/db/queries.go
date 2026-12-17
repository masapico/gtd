package db

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gtd/internal/model"
)

// CalculateNextDueDate は繰り返しルールに基づいて次回期日（YYYY-MM-DD）を算出します
func CalculateNextDueDate(baseDateStr string, recurrence string) string {
	var base time.Time
	var err error
	if baseDateStr != "" {
		base, err = time.Parse("2006-01-02", baseDateStr)
	}
	if err != nil || base.IsZero() {
		base = time.Now()
	}

	next := base
	switch recurrence {
	case "daily":
		next = next.AddDate(0, 0, 1)
	case "weekdays":
		next = next.AddDate(0, 0, 1)
		for next.Weekday() == time.Saturday || next.Weekday() == time.Sunday {
			next = next.AddDate(0, 0, 1)
		}
	case "weekly":
		next = next.AddDate(0, 0, 7)
	case "monthly":
		next = addMonths(next, 1)
	case "yearly":
		next = next.AddDate(1, 0, 0)
	default:
		return ""
	}

	// もし期日が過去の日付のまま完了された場合、今日以降の日付まで進める
	today := time.Now().Format("2006-01-02")
	for next.Format("2006-01-02") < today {
		switch recurrence {
		case "daily":
			next = next.AddDate(0, 0, 1)
		case "weekdays":
			next = next.AddDate(0, 0, 1)
			for next.Weekday() == time.Saturday || next.Weekday() == time.Sunday {
				next = next.AddDate(0, 0, 1)
			}
		case "weekly":
			next = next.AddDate(0, 0, 7)
		case "monthly":
			next = addMonths(next, 1)
		case "yearly":
			next = next.AddDate(1, 0, 0)
		}
	}

	return next.Format("2006-01-02")
}

func addMonths(t time.Time, months int) time.Time {
	year, month, day := t.Date()
	targetMonth := month + time.Month(months)
	firstOfTarget := time.Date(year, targetMonth, 1, 0, 0, 0, 0, t.Location())
	lastDay := firstOfTarget.AddDate(0, 1, -1).Day()
	targetDay := min(day, lastDay)
	return time.Date(firstOfTarget.Year(), firstOfTarget.Month(), targetDay, 0, 0, 0, 0, t.Location())
}

// GetSidebarCounts はサイドバーに表示する各ビューのタスク件数とプロジェクト件数を取得します
func GetSidebarCounts(db *sql.DB) (model.SidebarCounts, error) {
	counts := model.SidebarCounts{}
	rows, err := db.Query(`
		SELECT status, COUNT(*) 
		FROM items 
		GROUP BY status
	`)
	if err != nil {
		return counts, err
	}
	defer rows.Close()

	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return counts, err
		}
		switch status {
		case "inbox":
			counts.Inbox = count
		case "next":
			counts.Next = count
		case "waiting":
			counts.Waiting = count
		case "someday":
			counts.Someday = count
		case "reference":
			counts.Reference = count
		case "done":
			counts.Done = count
		}
	}
	if err := rows.Err(); err != nil {
		return counts, err
	}

	// Next Action件数は、item_state ビューの is_available = 1（開始日が未来のものを除き、順次プロジェクトで待機中のタスクも除いた実行可能タスク）をカウント
	_ = db.QueryRow(`
		SELECT COUNT(*) 
		FROM item_state 
		WHERE is_available = 1
	`).Scan(&counts.Next)

	// Scheduled (期限・予定): 期限超過または今日期限のタスク件数（赤色バッジ用）
	_ = db.QueryRow(`
		SELECT COUNT(*) 
		FROM items 
		WHERE status != 'done' 
		  AND due_date IS NOT NULL AND due_date != '' 
		  AND due_date <= date('now', 'localtime')
	`).Scan(&counts.ScheduledOverdueToday)

	// Scheduled (期限・予定): 期限付きまたは未来開始待ちの全タスク件数
	_ = db.QueryRow(`
		SELECT COUNT(*) 
		FROM items 
		WHERE status != 'done' 
		  AND (
		    (due_date IS NOT NULL AND due_date != '') 
		    OR 
		    (start_date IS NOT NULL AND start_date != '' AND start_date > date('now', 'localtime'))
		  )
	`).Scan(&counts.ScheduledTotal)

	// プロジェクト総数（active, done, someday）
	_ = db.QueryRow(`SELECT COUNT(*) FROM projects WHERE status = 'active'`).Scan(&counts.Projects)
	_ = db.QueryRow(`SELECT COUNT(*) FROM projects WHERE status = 'done'`).Scan(&counts.DoneProjects)
	_ = db.QueryRow(`SELECT COUNT(*) FROM projects WHERE status = 'someday'`).Scan(&counts.SomedayProjects)

	// 止まっているプロジェクト（実行可能なNext Actionが0件 かつ Waitingも0件のアクティブプロジェクト）
	_ = db.QueryRow(`
		SELECT COUNT(*) 
		FROM projects p 
		WHERE p.status = 'active' 
		  AND (SELECT COUNT(*) FROM items i JOIN item_state s ON i.id = s.id WHERE i.project_id = p.id AND s.is_available = 1) = 0
		  AND (SELECT COUNT(*) FROM items i WHERE i.project_id = p.id AND i.status = 'waiting') = 0
	`).Scan(&counts.StalledProjects)

	// 週次レビュー: 前回の完了からの日数と、進行中のレビューの有無
	counts.LastReviewDays = -1
	now := time.Now()
	if last, err := GetLastCompletedReview(db); err == nil && last != nil {
		counts.LastReviewDays = model.DaysSince(last.CompletedAt, now)
	}
	if cur, err := GetCurrentReview(db, now); err == nil && cur != nil && !cur.IsCompleted() {
		counts.ReviewInProgress = true
	}

	return counts, nil
}

// GetItems はフィルタ条件に従ってアイテム一覧を取得します
func GetItems(db *sql.DB, filter model.ItemFilter) ([]model.Item, error) {
	var conditions []string
	var args []any

	switch filter.View {
	case "":
		// ビュー指定なし: ステータスで絞り込まない
	case "project":
		// プロジェクト別表示の場合は全ステータス（または未完了優先）
		if filter.ProjectID != nil {
			conditions = append(conditions, "i.project_id = ?")
			args = append(args, *filter.ProjectID)
		}
	case "next":
		// item_state 導出ビューにより、status='next' かつ未来開始日除外かつ順次実行で未ブロックのもの
		conditions = append(conditions, "s.is_available = 1")
	case "scheduled":
		// 期限・予定ビュー: 未完了かつ（期日がある、または未来の開始日待ち）
		conditions = append(conditions, "i.status != 'done'")
		conditions = append(conditions, "((i.due_date IS NOT NULL AND i.due_date != '') OR (i.start_date IS NOT NULL AND i.start_date != '' AND i.start_date > date('now', 'localtime')))")
	default:
		conditions = append(conditions, "i.status = ?")
		args = append(args, filter.View)
	}

	if filter.ContextID != nil {
		conditions = append(conditions, "EXISTS (SELECT 1 FROM item_contexts ic WHERE ic.item_id = i.id AND ic.context_id = ?)")
		args = append(args, *filter.ContextID)
	}

	if filter.Search != "" {
		conditions = append(conditions, "(i.title LIKE ? OR i.body LIKE ?)")
		searchTerm := "%" + filter.Search + "%"
		args = append(args, searchTerm, searchTerm)
	}

	whereClause := ""
	if len(conditions) > 0 {
		whereClause = "WHERE " + strings.Join(conditions, " AND ")
	}

	// ビューに応じたソート順
	orderBy := "i.created_at DESC"
	switch filter.View {
	case "inbox":
		orderBy = "i.created_at ASC"
	case "next":
		orderBy = "CASE WHEN i.due_date IS NULL OR i.due_date = '' THEN 1 ELSE 0 END, i.due_date ASC, i.created_at DESC"
	case "scheduled":
		// 期日昇順（期限切れ→今日→未来）、期日なしの開始日待ちタスクは後方で開始日昇順
		orderBy = "CASE WHEN i.due_date IS NOT NULL AND i.due_date != '' THEN 0 ELSE 1 END, i.due_date ASC, i.start_date ASC, i.created_at ASC"
	case "waiting":
		// 長く待っているもの（催促の候補）から
		orderBy = "COALESCE(i.waiting_since, i.updated_at) ASC, i.id ASC"
	case "done":
		// 完了日時の新しい順（完了後にメモを直しても並びが変わらないように updated_at は使わない）
		orderBy = "COALESCE(i.completed_at, i.updated_at) DESC, i.id DESC"
	case "project":
		// プロジェクトビュー: ステータス順（Inbox → Next → Waiting → Someday → Reference → Done）、各ステータス内は手動順 (sort_order ASC, id ASC)
		orderBy = "CASE i.status WHEN 'inbox' THEN 1 WHEN 'next' THEN 2 WHEN 'waiting' THEN 3 WHEN 'someday' THEN 4 WHEN 'reference' THEN 5 ELSE 6 END, i.sort_order ASC, i.id ASC"
	}

	limitClause := ""
	if filter.Limit > 0 {
		limitClause = "LIMIT ?"
		args = append(args, filter.Limit)
	}

	query := fmt.Sprintf(`
		SELECT 
			i.id, i.project_id, COALESCE(p.name, '') AS project_name, 
			i.title, COALESCE(i.body, '') AS body, i.status, 
			i.sort_order, COALESCE(s.is_blocked, 0) AS is_blocked,
			i.start_date, i.due_date, i.recurrence, i.last_reviewed_at, i.completed_at, COALESCE(i.prev_status, ''),
			COALESCE(i.waiting_on, ''), i.waiting_since,
			i.created_at, i.updated_at,
			(SELECT COUNT(*) FROM attachments a WHERE a.item_id = i.id) AS attach_count
		FROM items i
		LEFT JOIN projects p ON i.project_id = p.id
		LEFT JOIN item_state s ON i.id = s.id
		%s
		ORDER BY %s
		%s
	`, whereClause, orderBy, limitClause)

	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []model.Item
	for rows.Next() {
		var it model.Item
		var pID sql.NullInt64
		var sDate sql.NullString
		var dDate sql.NullString
		var lRev sql.NullTime
		var cAt sql.NullTime
		var wSince sql.NullTime

		err := rows.Scan(
			&it.ID, &pID, &it.ProjectName,
			&it.Title, &it.Body, &it.Status,
			&it.SortOrder, &it.IsBlocked,
			&sDate, &dDate, &it.Recurrence, &lRev, &cAt, &it.PrevStatus,
			&it.WaitingOn, &wSince,
			&it.CreatedAt, &it.UpdatedAt,
			&it.AttachCount,
		)
		if err != nil {
			return nil, err
		}
		if cAt.Valid {
			it.CompletedAt = &cAt.Time
		}
		if wSince.Valid {
			it.WaitingSince = &wSince.Time
		}

		if pID.Valid {
			it.ProjectID = &pID.Int64
		}
		if sDate.Valid && sDate.String != "" {
			cleanDate, _, _ := strings.Cut(sDate.String, "T")
			it.StartDate = &cleanDate
		}
		if dDate.Valid && dDate.String != "" {
			cleanDate, _, _ := strings.Cut(dDate.String, "T")
			it.DueDate = &cleanDate
		}
		if lRev.Valid {
			it.LastReviewedAt = &lRev.Time
		}

		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// 各アイテムのContextを取得
	for idx := range items {
		ctxRows, err := db.Query(`
			SELECT c.id, c.name
			FROM contexts c
			JOIN item_contexts ic ON c.id = ic.context_id
			WHERE ic.item_id = ?
			ORDER BY c.name ASC
		`, items[idx].ID)
		if err == nil {
			var contexts []model.Context
			for ctxRows.Next() {
				var c model.Context
				if err := ctxRows.Scan(&c.ID, &c.Name); err == nil {
					contexts = append(contexts, c)
				}
			}
			ctxErr := ctxRows.Err()
			ctxRows.Close()
			if ctxErr != nil {
				return nil, ctxErr
			}
			items[idx].Contexts = contexts
		}
	}

	return items, nil
}

// GetItemByID は単一のアイテム（詳細情報、Context、Attachmentを含む）を取得します
func GetItemByID(db *sql.DB, id int64) (*model.Item, error) {
	row := db.QueryRow(`
		SELECT 
			i.id, i.project_id, COALESCE(p.name, '') AS project_name, 
			i.title, COALESCE(i.body, '') AS body, i.status, 
			i.sort_order, COALESCE(s.is_blocked, 0) AS is_blocked,
			i.start_date, i.due_date, i.recurrence, i.last_reviewed_at, i.completed_at, COALESCE(i.prev_status, ''),
			COALESCE(i.waiting_on, ''), i.waiting_since,
			i.created_at, i.updated_at
		FROM items i
		LEFT JOIN projects p ON i.project_id = p.id
		LEFT JOIN item_state s ON i.id = s.id
		WHERE i.id = ?
	`, id)

	var it model.Item
	var pID sql.NullInt64
	var sDate sql.NullString
	var dDate sql.NullString
	var lRev sql.NullTime
	var cAt sql.NullTime
	var wSince sql.NullTime

	err := row.Scan(
		&it.ID, &pID, &it.ProjectName,
		&it.Title, &it.Body, &it.Status,
		&it.SortOrder, &it.IsBlocked,
		&sDate, &dDate, &it.Recurrence, &lRev, &cAt, &it.PrevStatus,
		&it.WaitingOn, &wSince,
		&it.CreatedAt, &it.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	if cAt.Valid {
		it.CompletedAt = &cAt.Time
	}
	if wSince.Valid {
		it.WaitingSince = &wSince.Time
	}

	if pID.Valid {
		it.ProjectID = &pID.Int64
	}
	if sDate.Valid && sDate.String != "" {
		cleanDate, _, _ := strings.Cut(sDate.String, "T")
		it.StartDate = &cleanDate
	}
	if dDate.Valid && dDate.String != "" {
		cleanDate, _, _ := strings.Cut(dDate.String, "T")
		it.DueDate = &cleanDate
	}
	if lRev.Valid {
		it.LastReviewedAt = &lRev.Time
	}

	// Contexts取得
	ctxRows, err := db.Query(`
		SELECT c.id, c.name
		FROM contexts c
		JOIN item_contexts ic ON c.id = ic.context_id
		WHERE ic.item_id = ?
		ORDER BY c.name ASC
	`, it.ID)
	if err == nil {
		for ctxRows.Next() {
			var c model.Context
			if err := ctxRows.Scan(&c.ID, &c.Name); err == nil {
				it.Contexts = append(it.Contexts, c)
			}
		}
		ctxErr := ctxRows.Err()
		ctxRows.Close()
		if ctxErr != nil {
			return nil, ctxErr
		}
	}

	// Attachments取得
	attRows, err := db.Query(`
		SELECT id, item_id, COALESCE(label, ''), target, type, created_at
		FROM attachments
		WHERE item_id = ?
		ORDER BY created_at ASC
	`, it.ID)
	if err == nil {
		for attRows.Next() {
			var a model.Attachment
			if err := attRows.Scan(&a.ID, &a.ItemID, &a.Label, &a.Target, &a.Type, &a.CreatedAt); err == nil {
				it.Attachments = append(it.Attachments, a)
			}
		}
		attErr := attRows.Err()
		attRows.Close()
		if attErr != nil {
			return nil, attErr
		}
	}
	it.AttachCount = len(it.Attachments)

	return &it, nil
}

// CreateItem は新しいアイテムを登録します
func CreateItem(db *sql.DB, item *model.Item) (int64, error) {
	if item.Status == "" {
		item.Status = "inbox"
	}
	if item.Recurrence == "" {
		item.Recurrence = "none"
	}

	// プロジェクト所属かつ sort_order 未指定の場合は、同一プロジェクト内の最大sort_order+1を採番
	if item.ProjectID != nil && item.SortOrder == 0 {
		var maxOrder int
		_ = db.QueryRow("SELECT COALESCE(MAX(sort_order), 0) FROM items WHERE project_id = ?", *item.ProjectID).Scan(&maxOrder)
		item.SortOrder = maxOrder + 1
	}

	res, err := db.Exec(`
		INSERT INTO items (project_id, title, body, status, start_date, due_date, recurrence, sort_order, waiting_on, waiting_since)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''), CASE WHEN ? = 'waiting' THEN CURRENT_TIMESTAMP END)
	`, item.ProjectID, item.Title, item.Body, item.Status, item.StartDate, item.DueDate, item.Recurrence, item.SortOrder, item.WaitingOn, item.Status)
	if err != nil {
		return 0, err
	}

	id, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	item.ID = id

	// 単発アイテム等で sort_order が 0 の場合は、自身の id をデフォルトの順序値として設定
	if item.SortOrder == 0 {
		_, _ = db.Exec("UPDATE items SET sort_order = ? WHERE id = ?", id, id)
		item.SortOrder = int(id)
	}

	// Context の保存
	for _, ctx := range item.Contexts {
		_, _ = db.Exec("INSERT OR IGNORE INTO item_contexts (item_id, context_id) VALUES (?, ?)", id, ctx.ID)
	}

	return id, nil
}

// UpdateItem はアイテムの詳細情報を更新します
func UpdateItem(db *sql.DB, item *model.Item) error {
	// プロジェクト移動時は、移動先プロジェクトの末尾に sort_order を再割り当て
	if item.ProjectID != nil {
		var oldProjectID sql.NullInt64
		_ = db.QueryRow("SELECT project_id FROM items WHERE id = ?", item.ID).Scan(&oldProjectID)
		if !oldProjectID.Valid || oldProjectID.Int64 != *item.ProjectID {
			var maxOrder int
			_ = db.QueryRow("SELECT COALESCE(MAX(sort_order), 0) FROM items WHERE project_id = ?", *item.ProjectID).Scan(&maxOrder)
			item.SortOrder = maxOrder + 1
		}
	}

	// WaitingOnSet が false（フォームに相手欄がない）のときは相手を変更しない
	var waitingOn any
	if item.WaitingOnSet {
		waitingOn = strings.TrimSpace(item.WaitingOn)
	}

	_, err := db.Exec(`
		UPDATE items
		SET project_id = ?, title = ?, body = ?, start_date = ?, due_date = ?, recurrence = ?,
		    waiting_on = COALESCE(?, waiting_on),
		    sort_order = CASE WHEN ? > 0 THEN ? ELSE sort_order END,
		    `+statusTransitionSet+`,
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = ?
	`, slices.Concat(
		[]any{item.ProjectID, item.Title, item.Body, item.StartDate, item.DueDate, item.Recurrence, waitingOn, item.SortOrder, item.SortOrder},
		statusTransitionArgs(item.Status),
		[]any{item.ID},
	)...)
	return err
}

// statusTransitionSet は status を更新する UPDATE 文の SET 句に加える、ステータス遷移に伴う記録です。
// 新しい status は statusTransitionArgs でプレースホルダの数だけバインドします（SET 句の右辺の status は更新前の値を指す）。
//   - 他のステータス → done: completed_at に現在日時、prev_status に完了前のステータスを記録
//   - done → 他のステータス: completed_at を消す
//   - 他のステータス → waiting: waiting_since に現在日時を記録（waiting のまま・done から戻したときは元の日時を保つ）
//   - waiting / done 以外へ: waiting_since を消す（done は「元に戻す」で waiting に戻れるよう保持する）
const statusTransitionSet = `completed_at = CASE WHEN ? = 'done' THEN CASE WHEN status = 'done' THEN completed_at ELSE CURRENT_TIMESTAMP END ELSE NULL END,
		    prev_status = CASE WHEN ? = 'done' AND status != 'done' THEN status ELSE prev_status END,
		    waiting_since = CASE
		        WHEN ? = 'waiting' THEN CASE WHEN status IN ('waiting', 'done') AND waiting_since IS NOT NULL THEN waiting_since ELSE CURRENT_TIMESTAMP END
		        WHEN ? = 'done' THEN waiting_since
		        ELSE NULL END,
		    status = ?`

// statusTransitionArgs は statusTransitionSet のプレースホルダすべてに newStatus を割り当てる引数列を返します
func statusTransitionArgs(newStatus string) []any {
	args := make([]any, strings.Count(statusTransitionSet, "?"))
	for i := range args {
		args[i] = newStatus
	}
	return args
}

// StatusUndone は「完了を取り消して完了前のステータスへ戻す」ことを表す、UpdateItemStatus 専用の指定値です
const StatusUndone = "undone"

// UpdateItemStatus はステータスを変更します。繰り返しタスクが 'done' になった場合は次期タスクを自動生成します。
// newStatus に StatusUndone を渡すと、完了前のステータス（記録がなければ next）へ戻します。
// 戻り値の Item.Status は実際に設定したステータスです。
func UpdateItemStatus(db *sql.DB, id int64, newStatus string) (*model.Item, error) {
	it, err := GetItemByID(db, id)
	if err != nil {
		return nil, err
	}

	if newStatus == StatusUndone {
		newStatus = "next"
		switch it.PrevStatus {
		case "inbox", "next", "waiting", "someday", "reference":
			newStatus = it.PrevStatus
		}
	}

	// 繰り返しタスクが完了（done）された場合、次期タスクを自動生成
	if newStatus == "done" && it.Recurrence != "none" && it.Recurrence != "" {
		baseDate := ""
		if it.DueDate != nil {
			baseDate = *it.DueDate
		}
		nextDue := CalculateNextDueDate(baseDate, it.Recurrence)

		var nextStart *string
		if it.StartDate != nil && *it.StartDate != "" {
			ns := CalculateNextDueDate(*it.StartDate, it.Recurrence)
			nextStart = &ns
		}

		// 次回インスタンスを生成（元タスクの sort_order を引き継ぎ、順次プロジェクト内での位置を保持）
		nextItem := &model.Item{
			ProjectID:  it.ProjectID,
			Title:      it.Title,
			Body:       it.Body,
			Status:     "next",
			SortOrder:  it.SortOrder,
			StartDate:  nextStart,
			DueDate:    &nextDue,
			Recurrence: it.Recurrence,
			Contexts:   it.Contexts,
		}
		_, _ = CreateItem(db, nextItem)

		// 完了した現在のタスクは完了ログとして残し、重複自動生成を防ぐため recurrence を 'none' に解除
		_, _ = db.Exec(`UPDATE items SET recurrence = 'none' WHERE id = ?`, id)
	}

	_, err = db.Exec(`
		UPDATE items
		SET `+statusTransitionSet+`, updated_at = CURRENT_TIMESTAMP
		WHERE id = ?
	`, append(statusTransitionArgs(newStatus), id)...)
	if err != nil {
		return nil, err
	}

	it.Status = newStatus
	return it, nil
}

// SetWaitingOn は Waiting For の相手を設定します（空文字は未設定に戻す）
func SetWaitingOn(db *sql.DB, id int64, name string) error {
	_, err := db.Exec(`UPDATE items SET waiting_on = NULLIF(?, ''), updated_at = CURRENT_TIMESTAMP WHERE id = ?`, strings.TrimSpace(name), id)
	return err
}

// AssignItemToProject はアイテムをプロジェクトに移し、移動先の末尾に並べます（すでに所属していれば何もしない）
func AssignItemToProject(db *sql.DB, id, projectID int64) error {
	_, err := db.Exec(`
		UPDATE items
		SET project_id = ?1,
		    sort_order = (SELECT COALESCE(MAX(sort_order), 0) + 1 FROM items WHERE project_id = ?1),
		    updated_at = CURRENT_TIMESTAMP
		WHERE id = ?2 AND (project_id IS NULL OR project_id != ?1)
	`, projectID, id)
	return err
}

// GetWaitingPeople は Waiting For の相手として使われた名前を、最近使った順に最大 limit 件返します
func GetWaitingPeople(db *sql.DB, limit int) ([]string, error) {
	rows, err := db.Query(`
		SELECT waiting_on FROM items
		WHERE waiting_on IS NOT NULL AND waiting_on != ''
		GROUP BY waiting_on
		ORDER BY MAX(updated_at) DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		names = append(names, n)
	}
	return names, rows.Err()
}

// DeleteItem はアイテムを削除します（カスケードにより関連Context・Attachmentレコードも削除）
func DeleteItem(db *sql.DB, id int64) error {
	_, err := db.Exec(`DELETE FROM items WHERE id = ?`, id)
	return err
}

// ToggleItemContext はアイテムへのContextタグを付加・解除します
func ToggleItemContext(db *sql.DB, itemID int64, contextID int64) error {
	var count int
	err := db.QueryRow(`
		SELECT COUNT(*) FROM item_contexts WHERE item_id = ? AND context_id = ?
	`, itemID, contextID).Scan(&count)
	if err != nil {
		return err
	}

	if count > 0 {
		_, err = db.Exec(`DELETE FROM item_contexts WHERE item_id = ? AND context_id = ?`, itemID, contextID)
	} else {
		_, err = db.Exec(`INSERT OR IGNORE INTO item_contexts (item_id, context_id) VALUES (?, ?)`, itemID, contextID)
	}
	return err
}

// Projects Queries

// GetProjects はステータス別にプロジェクト一覧（実行可能なNext Action数、Waiting数付き）を取得します
func GetProjects(db *sql.DB, status string) ([]model.Project, error) {
	query := `
		SELECT 
			p.id, p.name, COALESCE(p.description, ''), p.status, COALESCE(p.type, 'parallel') AS type,
			p.last_reviewed_at, p.created_at, p.updated_at,
			(SELECT COUNT(*) FROM items i JOIN item_state s ON i.id = s.id WHERE i.project_id = p.id AND s.is_available = 1) AS next_action_count,
			(SELECT COUNT(*) FROM items i WHERE i.project_id = p.id AND i.status = 'waiting') AS waiting_count,
			(SELECT COUNT(*) FROM items i WHERE i.project_id = p.id AND i.status NOT IN ('done', 'reference')) AS total_item_count
		FROM projects p
	`
	var rows *sql.Rows
	var err error
	if status != "" {
		query += " WHERE p.status = ? ORDER BY p.name ASC"
		rows, err = db.Query(query, status)
	} else {
		query += " ORDER BY p.name ASC"
		rows, err = db.Query(query)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var projects []model.Project
	for rows.Next() {
		var p model.Project
		var lRev sql.NullTime
		err := rows.Scan(
			&p.ID, &p.Name, &p.Description, &p.Status, &p.Type,
			&lRev, &p.CreatedAt, &p.UpdatedAt,
			&p.NextActionCount, &p.WaitingCount, &p.TotalItemCount,
		)
		if err != nil {
			return nil, err
		}
		if lRev.Valid {
			p.LastReviewedAt = &lRev.Time
		}
		projects = append(projects, p)
	}
	return projects, rows.Err()
}

// GetProjectByID は単一のプロジェクトを取得します
func GetProjectByID(db *sql.DB, id int64) (*model.Project, error) {
	row := db.QueryRow(`
		SELECT 
			p.id, p.name, COALESCE(p.description, ''), p.status, COALESCE(p.type, 'parallel') AS type,
			p.last_reviewed_at, p.created_at, p.updated_at,
			(SELECT COUNT(*) FROM items i JOIN item_state s ON i.id = s.id WHERE i.project_id = p.id AND s.is_available = 1) AS next_action_count,
			(SELECT COUNT(*) FROM items i WHERE i.project_id = p.id AND i.status = 'waiting') AS waiting_count,
			(SELECT COUNT(*) FROM items i WHERE i.project_id = p.id AND i.status NOT IN ('done', 'reference')) AS total_item_count
		FROM projects p
		WHERE p.id = ?
	`, id)

	var p model.Project
	var lRev sql.NullTime
	err := row.Scan(
		&p.ID, &p.Name, &p.Description, &p.Status, &p.Type,
		&lRev, &p.CreatedAt, &p.UpdatedAt,
		&p.NextActionCount, &p.WaitingCount, &p.TotalItemCount,
	)
	if err != nil {
		return nil, err
	}
	if lRev.Valid {
		p.LastReviewedAt = &lRev.Time
	}
	return &p, nil
}

// CreateProject は新しいプロジェクトを作成します
func CreateProject(db *sql.DB, p *model.Project) (int64, error) {
	if p.Status == "" {
		p.Status = "active"
	}
	if p.Type == "" {
		p.Type = "parallel"
	}
	res, err := db.Exec(`
		INSERT INTO projects (name, description, status, type)
		VALUES (?, ?, ?, ?)
	`, p.Name, p.Description, p.Status, p.Type)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// ConvertItemToProject はアイテムをプロジェクトに昇格させます（1 トランザクション）。
//   - アイテムのタイトルをプロジェクト名、本文を説明にした進行中プロジェクトを作る
//   - firstAction が空でなければ、その名前の Next Action をプロジェクトに作る
//   - 元のアイテムは、本文か添付があれば資料（reference）としてプロジェクトに移し、なければ削除する
//
// 戻り値は作成したプロジェクトの ID、最初の Next Action の ID（作らなければ 0）、元のアイテムを残したかです。
func ConvertItemToProject(database *sql.DB, itemID int64, firstAction string) (projectID, firstActionID int64, kept bool, err error) {
	it, err := GetItemByID(database, itemID)
	if err != nil {
		return 0, 0, false, err
	}

	tx, err := database.Begin()
	if err != nil {
		return 0, 0, false, err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()

	res, err := tx.Exec(`INSERT INTO projects (name, description, status, type) VALUES (?, ?, 'active', 'parallel')`,
		it.Title, strings.TrimSpace(it.Body))
	if err != nil {
		return 0, 0, false, err
	}
	if projectID, err = res.LastInsertId(); err != nil {
		return 0, 0, false, err
	}

	order := 1
	if firstAction = strings.TrimSpace(firstAction); firstAction != "" {
		res, err = tx.Exec(`INSERT INTO items (project_id, title, body, status, recurrence, sort_order) VALUES (?, ?, '', 'next', 'none', ?)`,
			projectID, firstAction, order)
		if err != nil {
			return 0, 0, false, err
		}
		if firstActionID, err = res.LastInsertId(); err != nil {
			return 0, 0, false, err
		}
		// 元のアイテムのコンテキストは最初の Next Action に引き継ぐ
		for _, c := range it.Contexts {
			if _, err = tx.Exec(`INSERT OR IGNORE INTO item_contexts (item_id, context_id) VALUES (?, ?)`, firstActionID, c.ID); err != nil {
				return 0, 0, false, err
			}
		}
		order++
	}

	kept = strings.TrimSpace(it.Body) != "" || it.AttachCount > 0
	if kept {
		_, err = tx.Exec(`UPDATE items SET project_id = ?, sort_order = ?, `+statusTransitionSet+`, updated_at = CURRENT_TIMESTAMP WHERE id = ?`,
			slices.Concat([]any{projectID, order}, statusTransitionArgs("reference"), []any{itemID})...)
	} else {
		_, err = tx.Exec(`DELETE FROM items WHERE id = ?`, itemID)
	}
	if err != nil {
		return 0, 0, false, err
	}

	if err = tx.Commit(); err != nil {
		return 0, 0, false, err
	}
	return projectID, firstActionID, kept, nil
}

// UpdateProject はプロジェクト情報を更新します
func UpdateProject(db *sql.DB, p *model.Project) error {
	typeClause := ""
	args := []any{p.Name, p.Description, p.Status}
	if p.Type != "" {
		typeClause = ", type = ?"
		args = append(args, p.Type)
	}
	args = append(args, p.ID)

	query := fmt.Sprintf(`
		UPDATE projects
		SET name = ?, description = ?, status = ?%s, updated_at = CURRENT_TIMESTAMP
		WHERE id = ?
	`, typeClause)
	_, err := db.Exec(query, args...)
	return err
}

// UpdateProjectType はプロジェクトの実行種別 ('parallel' または 'sequential') を更新します
func UpdateProjectType(db *sql.DB, id int64, projectType string) error {
	if projectType != "parallel" && projectType != "sequential" {
		return fmt.Errorf("invalid project type: %s", projectType)
	}
	_, err := db.Exec(`
		UPDATE projects
		SET type = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ?
	`, projectType, id)
	return err
}

// reorderGroup は並び替えの単位（画面上のセクション）を表すキーを返します。
// 順次プロジェクトでは Next と Waiting が 1 つの「ステップ」列に統合されて表示されるため同じグループになります。
func reorderGroup(status string, sequential bool) string {
	if sequential && (status == "next" || status == "waiting") {
		return "steps"
	}
	return status
}

type orderedItem struct {
	id    int64
	group string
}

// loadProjectOrder はプロジェクト内の全アイテムを表示順 (sort_order ASC, id ASC) で、並び替えグループ付きで返します
func loadProjectOrder(tx *sql.Tx, projectID int64) ([]orderedItem, error) {
	var projectType string
	if err := tx.QueryRow("SELECT type FROM projects WHERE id = ?", projectID).Scan(&projectType); err != nil {
		return nil, err
	}
	sequential := projectType == "sequential"

	rows, err := tx.Query(`
		SELECT id, status
		FROM items
		WHERE project_id = ?
		ORDER BY sort_order ASC, id ASC
	`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []orderedItem
	for rows.Next() {
		var it orderedItem
		var status string
		if err := rows.Scan(&it.id, &status); err != nil {
			return nil, err
		}
		it.group = reorderGroup(status, sequential)
		items = append(items, it)
	}
	return items, rows.Err()
}

// saveProjectOrder は与えられた順序で sort_order を 1..N に正規化して保存します
func saveProjectOrder(tx *sql.Tx, items []orderedItem) error {
	stmt, err := tx.Prepare("UPDATE items SET sort_order = ? WHERE id = ?")
	if err != nil {
		return err
	}
	defer stmt.Close()

	for i, it := range items {
		if _, err := stmt.Exec(i+1, it.id); err != nil {
			return err
		}
	}
	return nil
}

// MoveItem は指定アイテムを、同じセクション（並び替えグループ）内で上(up)または下(down)へ 1 つ移動します。
// 間に別ステータスのアイテムがあっても飛ばして、画面上の隣と入れ替えます。完了済みアイテムは移動しません。
func MoveItem(db *sql.DB, id int64, dir string) error {
	if dir != "up" && dir != "down" {
		return fmt.Errorf("invalid direction: %s", dir)
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var projectID sql.NullInt64
	err = tx.QueryRow("SELECT project_id FROM items WHERE id = ?", id).Scan(&projectID)
	if err != nil {
		return err
	}
	if !projectID.Valid {
		return fmt.Errorf("item does not belong to a project")
	}

	items, err := loadProjectOrder(tx, projectID.Int64)
	if err != nil {
		return err
	}

	targetIdx := -1
	for i, it := range items {
		if it.id == id {
			targetIdx = i
			break
		}
	}
	if targetIdx == -1 {
		return fmt.Errorf("item not found in project items")
	}
	group := items[targetIdx].group
	if group == "done" {
		return nil
	}

	step := -1
	if dir == "down" {
		step = 1
	}
	swapIdx := -1
	for i := targetIdx + step; i >= 0 && i < len(items); i += step {
		if items[i].group == group {
			swapIdx = i
			break
		}
	}
	if swapIdx == -1 {
		return nil // セクションの端
	}

	items[targetIdx], items[swapIdx] = items[swapIdx], items[targetIdx]
	if err := saveProjectOrder(tx, items); err != nil {
		return err
	}
	return tx.Commit()
}

// ErrInvalidReorder は ReorderItems に渡された ID 列が不正な場合のエラーです
var ErrInvalidReorder = errors.New("invalid reorder request")

// ReorderItems はプロジェクト内の 1 セクション（同一の並び替えグループ）を orderedIDs の順に並べ替えます。
// orderedIDs が占めていた位置（スロット）だけを埋め直すため、他セクションのアイテムの相対位置は変わりません。
func ReorderItems(db *sql.DB, projectID int64, orderedIDs []int64) error {
	if len(orderedIDs) == 0 {
		return fmt.Errorf("%w: no items to reorder", ErrInvalidReorder)
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	items, err := loadProjectOrder(tx, projectID)
	if err != nil {
		return err
	}

	groupByID := make(map[int64]string, len(items))
	for _, it := range items {
		groupByID[it.id] = it.group
	}

	wanted := make(map[int64]bool, len(orderedIDs))
	group := ""
	for _, id := range orderedIDs {
		g, ok := groupByID[id]
		if !ok {
			return fmt.Errorf("%w: item %d does not belong to project %d", ErrInvalidReorder, id, projectID)
		}
		if wanted[id] {
			return fmt.Errorf("%w: duplicate item id %d", ErrInvalidReorder, id)
		}
		if group == "" {
			group = g
		} else if g != group {
			return fmt.Errorf("%w: items must belong to the same section", ErrInvalidReorder)
		}
		wanted[id] = true
	}
	if group == "done" {
		return fmt.Errorf("%w: completed items cannot be reordered", ErrInvalidReorder)
	}

	// スロット保持: 対象 ID が占めていた位置に、新しい順序で ID を割り当て直す
	next := 0
	for i, it := range items {
		if wanted[it.id] {
			items[i] = orderedItem{id: orderedIDs[next], group: group}
			next++
		}
	}

	if err := saveProjectOrder(tx, items); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateProjectStatus はプロジェクトのステータスを変更します
func UpdateProjectStatus(db *sql.DB, id int64, status string) error {
	_, err := db.Exec(`
		UPDATE projects
		SET status = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ?
	`, status, id)
	return err
}

// DeleteProject はプロジェクトを削除します（所属アイテムのproject_idはNULLになります）
func DeleteProject(db *sql.DB, id int64) error {
	_, err := db.Exec(`DELETE FROM projects WHERE id = ?`, id)
	return err
}

// MarkProjectReviewed はプロジェクトのレビュー日時を現在日時に更新します
func MarkProjectReviewed(db *sql.DB, id int64) error {
	_, err := db.Exec(`
		UPDATE projects
		SET last_reviewed_at = CURRENT_TIMESTAMP
		WHERE id = ?
	`, id)
	return err
}

// Contexts Queries

// GetContexts は全コンテキスト（タスク件数付き）を取得します
func GetContexts(db *sql.DB) ([]model.Context, error) {
	rows, err := db.Query(`
		SELECT c.id, c.name, COUNT(ic.item_id) AS item_count
		FROM contexts c
		LEFT JOIN item_contexts ic ON c.id = ic.context_id
		LEFT JOIN items i ON ic.item_id = i.id AND i.status != 'done'
		GROUP BY c.id
		ORDER BY c.name ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var contexts []model.Context
	for rows.Next() {
		var c model.Context
		if err := rows.Scan(&c.ID, &c.Name, &c.ItemCount); err != nil {
			return nil, err
		}
		contexts = append(contexts, c)
	}
	return contexts, rows.Err()
}

// CreateContext は新しいコンテキストタグを作成します
func CreateContext(db *sql.DB, name string) (int64, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, fmt.Errorf("context name cannot be empty")
	}
	if !strings.HasPrefix(name, "#") && !strings.HasPrefix(name, "@") {
		name = "#" + name
	}
	res, err := db.Exec(`INSERT OR IGNORE INTO contexts (name) VALUES (?)`, name)
	if err != nil {
		return 0, err
	}
	// INSERT OR IGNORE で無視された場合も LastInsertId は直前の挿入IDを返すため、影響行数で判定する
	if n, err := res.RowsAffected(); err != nil {
		return 0, err
	} else if n == 0 {
		// すでに存在している場合は既存のIDを取得
		existing, err := GetContextByName(db, name)
		if err != nil {
			return 0, err
		}
		return existing.ID, nil
	}
	return res.LastInsertId()
}

// GetContextByName は指定された名前のコンテキストを取得します
func GetContextByName(db *sql.DB, name string) (*model.Context, error) {
	name = strings.TrimSpace(name)
	row := db.QueryRow(`SELECT id, name FROM contexts WHERE name = ?`, name)
	var c model.Context
	if err := row.Scan(&c.ID, &c.Name); err != nil {
		return nil, err
	}
	return &c, nil
}

// GetContextByID は指定されたIDのコンテキストを取得します
func GetContextByID(db *sql.DB, id int64) (*model.Context, error) {
	row := db.QueryRow(`
		SELECT c.id, c.name, COUNT(ic.item_id) AS item_count
		FROM contexts c
		LEFT JOIN item_contexts ic ON c.id = ic.context_id
		LEFT JOIN items i ON ic.item_id = i.id AND i.status != 'done'
		WHERE c.id = ?
		GROUP BY c.id
	`, id)
	var c model.Context
	if err := row.Scan(&c.ID, &c.Name, &c.ItemCount); err != nil {
		return nil, err
	}
	return &c, nil
}

// FindOrCreateContext はコンテキストが存在すれば取得し、無ければ新規作成して取得します
func FindOrCreateContext(db *sql.DB, name string) (*model.Context, error) {
	id, err := CreateContext(db, name)
	if err != nil {
		return nil, err
	}
	return GetContextByID(db, id)
}

// UpdateContext はコンテキスト名を変更します
func UpdateContext(db *sql.DB, id int64, newName string) error {
	newName = strings.TrimSpace(newName)
	if newName == "" {
		return fmt.Errorf("context name cannot be empty")
	}
	if !strings.HasPrefix(newName, "#") && !strings.HasPrefix(newName, "@") {
		newName = "#" + newName
	}
	_, err := db.Exec(`UPDATE contexts SET name = ? WHERE id = ?`, newName, id)
	return err
}

// DeleteContext はコンテキストを削除します
func DeleteContext(db *sql.DB, id int64) error {
	_, err := db.Exec(`DELETE FROM contexts WHERE id = ?`, id)
	return err
}

// Attachments Queries

// GetAttachmentsByItemID はアイテムに紐づく全添付ファイルを取得します
func GetAttachmentsByItemID(db *sql.DB, itemID int64) ([]model.Attachment, error) {
	rows, err := db.Query(`
		SELECT id, item_id, COALESCE(label, ''), target, type, created_at
		FROM attachments
		WHERE item_id = ?
		ORDER BY created_at ASC
	`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []model.Attachment
	for rows.Next() {
		var a model.Attachment
		if err := rows.Scan(&a.ID, &a.ItemID, &a.Label, &a.Target, &a.Type, &a.CreatedAt); err != nil {
			return nil, err
		}
		list = append(list, a)
	}
	return list, rows.Err()
}

// GetAttachmentByID は単一の添付ファイルを取得します
func GetAttachmentByID(db *sql.DB, id int64) (*model.Attachment, error) {
	row := db.QueryRow(`
		SELECT id, item_id, COALESCE(label, ''), target, type, created_at
		FROM attachments
		WHERE id = ?
	`, id)
	var a model.Attachment
	if err := row.Scan(&a.ID, &a.ItemID, &a.Label, &a.Target, &a.Type, &a.CreatedAt); err != nil {
		return nil, err
	}
	return &a, nil
}

// CreateAttachment は添付ファイルレコードを作成します
func CreateAttachment(db *sql.DB, a *model.Attachment) (int64, error) {
	res, err := db.Exec(`
		INSERT INTO attachments (item_id, label, target, type)
		VALUES (?, ?, ?, ?)
	`, a.ItemID, a.Label, a.Target, a.Type)
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// DeleteAttachment は添付ファイルを削除します
func DeleteAttachment(db *sql.DB, id int64) (*model.Attachment, error) {
	att, err := GetAttachmentByID(db, id)
	if err != nil {
		return nil, err
	}
	_, err = db.Exec(`DELETE FROM attachments WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	return att, nil
}

// UpdateAttachmentLabel は添付ファイルの名称・ラベルを更新します
func UpdateAttachmentLabel(db *sql.DB, id int64, label string) error {
	res, err := db.Exec(`UPDATE attachments SET label = ? WHERE id = ?`, label, id)
	if err != nil {
		return err
	}
	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// Review Queries

// GetInboxItems は週次レビュー Step 1 用の未処理アイテム一覧を取得します
func GetInboxItems(db *sql.DB) ([]model.Item, error) {
	return GetItems(db, model.ItemFilter{View: "inbox"})
}

// GetActiveProjectsForReview は週次レビュー Step 2 用に、実行可能なNext Action数昇順でアクティブプロジェクト一覧を取得します
func GetActiveProjectsForReview(db *sql.DB) ([]model.Project, error) {
	rows, err := db.Query(`
		SELECT 
			p.id, p.name, COALESCE(p.description, ''), p.status, COALESCE(p.type, 'parallel') AS type,
			p.last_reviewed_at, p.created_at, p.updated_at,
			(SELECT COUNT(*) FROM items i JOIN item_state s ON i.id = s.id WHERE i.project_id = p.id AND s.is_available = 1) AS next_action_count,
			(SELECT COUNT(*) FROM items i WHERE i.project_id = p.id AND i.status = 'waiting') AS waiting_count,
			(SELECT COUNT(*) FROM items it WHERE it.project_id = p.id AND it.status NOT IN ('done', 'reference')) AS total_item_count
		FROM projects p
		WHERE p.status = 'active'
		ORDER BY next_action_count ASC, p.id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var projects []model.Project
	for rows.Next() {
		var p model.Project
		var lRev sql.NullTime
		if err := rows.Scan(
			&p.ID, &p.Name, &p.Description, &p.Status, &p.Type,
			&lRev, &p.CreatedAt, &p.UpdatedAt,
			&p.NextActionCount, &p.WaitingCount, &p.TotalItemCount,
		); err != nil {
			return nil, err
		}
		if lRev.Valid {
			p.LastReviewedAt = &lRev.Time
		}
		projects = append(projects, p)
	}
	return projects, rows.Err()
}

// GetStaleItemsForReview は週次レビュー Step 3 用に、7日以上棚卸しされていない Waiting / Someday アイテムを取得します
func GetStaleItemsForReview(db *sql.DB) ([]model.Item, error) {
	rows, err := db.Query(`
		SELECT 
			i.id, i.project_id, COALESCE(p.name, '') AS project_name, 
			i.title, COALESCE(i.body, '') AS body, i.status, 
			i.due_date, i.recurrence, i.last_reviewed_at, i.created_at, i.updated_at,
			(SELECT COUNT(*) FROM attachments a WHERE a.item_id = i.id) AS attach_count
		FROM items i
		LEFT JOIN projects p ON i.project_id = p.id
		WHERE i.status IN ('waiting', 'someday')
		  AND (i.last_reviewed_at IS NULL OR i.last_reviewed_at <= datetime('now', '-7 days'))
		ORDER BY i.status ASC, i.created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var items []model.Item
	for rows.Next() {
		var it model.Item
		var pID sql.NullInt64
		var dDate sql.NullString
		var lRev sql.NullTime

		if err := rows.Scan(
			&it.ID, &pID, &it.ProjectName,
			&it.Title, &it.Body, &it.Status,
			&dDate, &it.Recurrence, &lRev,
			&it.CreatedAt, &it.UpdatedAt,
			&it.AttachCount,
		); err != nil {
			return nil, err
		}

		if pID.Valid {
			it.ProjectID = &pID.Int64
		}
		if dDate.Valid && dDate.String != "" {
			cleanDate, _, _ := strings.Cut(dDate.String, "T")
			it.DueDate = &cleanDate
		}
		if lRev.Valid {
			it.LastReviewedAt = &lRev.Time
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

// MarkItemReviewed はアイテムのレビュー日時を現在日時に更新します
func MarkItemReviewed(db *sql.DB, id int64) error {
	_, err := db.Exec(`
		UPDATE items
		SET last_reviewed_at = CURRENT_TIMESTAMP
		WHERE id = ?
	`, id)
	return err
}

// SearchOmni はタイトル、メモ、プロジェクト名、添付ファイルから横断検索を実行します
func SearchOmni(database *sql.DB, query string, itemLimit, attachLimit int) (*model.OmniSearchResult, error) {
	query = strings.TrimSpace(query)
	result := &model.OmniSearchResult{
		Query: query,
	}
	if query == "" {
		return result, nil
	}

	searchTerm := "%" + query + "%"
	prefixTerm := query + "%"

	if itemLimit <= 0 {
		itemLimit = 20
	}
	if attachLimit <= 0 {
		attachLimit = 10
	}

	// 1. Items 検索（タイトル、本文、プロジェクト名を検索）
	// タイトル前方一致 > タイトル部分一致 > 未完了優先 > 作成日降順
	itemQuery := `
		SELECT 
			i.id, i.project_id, COALESCE(p.name, '') AS project_name, 
			i.title, COALESCE(i.body, '') AS body, i.status, 
			i.start_date, i.due_date, i.recurrence, i.last_reviewed_at, i.created_at, i.updated_at,
			(SELECT COUNT(*) FROM attachments a WHERE a.item_id = i.id) AS attach_count
		FROM items i
		LEFT JOIN projects p ON i.project_id = p.id
		WHERE i.title LIKE ? OR i.body LIKE ? OR p.name LIKE ?
		ORDER BY 
			CASE WHEN i.title LIKE ? THEN 0 ELSE 1 END,
			CASE WHEN i.title LIKE ? THEN 0 ELSE 1 END,
			CASE WHEN i.status != 'done' THEN 0 ELSE 1 END,
			i.created_at DESC
		LIMIT ?
	`
	rows, err := database.Query(itemQuery, searchTerm, searchTerm, searchTerm, prefixTerm, searchTerm, itemLimit)
	if err != nil {
		return nil, fmt.Errorf("item search query failed: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var it model.Item
		var pID sql.NullInt64
		var sDate sql.NullString
		var dDate sql.NullString
		var lRev sql.NullTime

		if err := rows.Scan(
			&it.ID, &pID, &it.ProjectName,
			&it.Title, &it.Body, &it.Status,
			&sDate, &dDate, &it.Recurrence, &lRev,
			&it.CreatedAt, &it.UpdatedAt,
			&it.AttachCount,
		); err != nil {
			return nil, fmt.Errorf("item search scan failed: %w", err)
		}

		if pID.Valid {
			it.ProjectID = &pID.Int64
		}
		if sDate.Valid && sDate.String != "" {
			cleanDate, _, _ := strings.Cut(sDate.String, "T")
			it.StartDate = &cleanDate
		}
		if dDate.Valid && dDate.String != "" {
			cleanDate, _, _ := strings.Cut(dDate.String, "T")
			it.DueDate = &cleanDate
		}
		if lRev.Valid {
			it.LastReviewedAt = &lRev.Time
		}

		result.Items = append(result.Items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("item search iteration failed: %w", err)
	}

	// 2. Attachments 検索（ラベル、パス/URL/ファイル名を検索）
	attachQuery := `
		SELECT 
			a.id, a.item_id, COALESCE(a.label, ''), a.target, a.type, 
			i.title AS item_title, i.status AS item_status
		FROM attachments a
		JOIN items i ON a.item_id = i.id
		WHERE a.label LIKE ? OR a.target LIKE ?
		ORDER BY 
			CASE WHEN i.status != 'done' THEN 0 ELSE 1 END,
			a.created_at DESC
		LIMIT ?
	`
	attRows, err := database.Query(attachQuery, searchTerm, searchTerm, attachLimit)
	if err != nil {
		return nil, fmt.Errorf("attachment search query failed: %w", err)
	}
	defer attRows.Close()

	for attRows.Next() {
		var a model.OmniAttachmentResult
		if err := attRows.Scan(
			&a.ID, &a.ItemID, &a.Label, &a.Target, &a.Type,
			&a.ItemTitle, &a.ItemStatus,
		); err != nil {
			return nil, fmt.Errorf("attachment search scan failed: %w", err)
		}

		lowerQuery := strings.ToLower(query)
		if strings.Contains(strings.ToLower(a.Label), lowerQuery) {
			a.MatchField = "label"
		} else {
			a.MatchField = "target"
		}

		result.Attachments = append(result.Attachments, a)
	}
	if err := attRows.Err(); err != nil {
		return nil, fmt.Errorf("attachment search iteration failed: %w", err)
	}

	// 3. Launchers 検索（名前、キーワード/説明、パスを検索）
	launchers, err := SearchLaunchers(database, query, 10)
	if err != nil {
		return nil, fmt.Errorf("launcher search failed: %w", err)
	}
	result.Launchers = launchers

	result.TotalCount = len(result.Launchers) + len(result.Items) + len(result.Attachments)
	return result, nil
}

// CreateLauncher は新しいランチャーを作成します
func CreateLauncher(database *sql.DB, l *model.Launcher) (int64, error) {
	if l.Type == "" {
		l.Type = "app"
	}
	query := `
		INSERT INTO launchers (name, target, type, description)
		VALUES (?, ?, ?, ?)
	`
	res, err := database.Exec(query, l.Name, l.Target, l.Type, l.Description)
	if err != nil {
		return 0, fmt.Errorf("failed to create launcher: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("failed to get launcher last insert id: %w", err)
	}
	l.ID = id
	return id, nil
}

// GetLauncherByID は指定されたIDのランチャーを取得します
func GetLauncherByID(database *sql.DB, id int64) (*model.Launcher, error) {
	query := `
		SELECT id, name, target, type, COALESCE(description, ''), created_at, updated_at
		FROM launchers
		WHERE id = ?
	`
	var l model.Launcher
	err := database.QueryRow(query, id).Scan(
		&l.ID, &l.Name, &l.Target, &l.Type, &l.Description, &l.CreatedAt, &l.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	return &l, nil
}

// GetAllLaunchers はすべてのランチャーを名前順で取得します
func GetAllLaunchers(database *sql.DB) ([]model.Launcher, error) {
	query := `
		SELECT id, name, target, type, COALESCE(description, ''), created_at, updated_at
		FROM launchers
		ORDER BY name COLLATE NOCASE ASC, id ASC
	`
	rows, err := database.Query(query)
	if err != nil {
		return nil, fmt.Errorf("failed to query all launchers: %w", err)
	}
	defer rows.Close()

	var launchers []model.Launcher
	for rows.Next() {
		var l model.Launcher
		if err := rows.Scan(
			&l.ID, &l.Name, &l.Target, &l.Type, &l.Description, &l.CreatedAt, &l.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("failed to scan launcher: %w", err)
		}
		launchers = append(launchers, l)
	}
	return launchers, rows.Err()
}

// UpdateLauncher は既存のランチャーを更新します
func UpdateLauncher(database *sql.DB, l *model.Launcher) error {
	if l.Type == "" {
		l.Type = "app"
	}
	query := `
		UPDATE launchers
		SET name = ?, target = ?, type = ?, description = ?, updated_at = CURRENT_TIMESTAMP
		WHERE id = ?
	`
	res, err := database.Exec(query, l.Name, l.Target, l.Type, l.Description, l.ID)
	if err != nil {
		return fmt.Errorf("failed to update launcher: %w", err)
	}
	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteLauncher は指定されたIDのランチャーを削除します
func DeleteLauncher(database *sql.DB, id int64) error {
	query := `DELETE FROM launchers WHERE id = ?`
	res, err := database.Exec(query, id)
	if err != nil {
		return fmt.Errorf("failed to delete launcher: %w", err)
	}
	rowsAffected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("failed to get rows affected: %w", err)
	}
	if rowsAffected == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// SearchLaunchers は名前、説明、ターゲットからランチャーを検索します
func SearchLaunchers(database *sql.DB, query string, limit int) ([]model.Launcher, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 10
	}

	searchTerm := "%" + query + "%"
	prefixTerm := query + "%"

	sqlQuery := `
		SELECT id, name, target, type, COALESCE(description, ''), created_at, updated_at
		FROM launchers
		WHERE name LIKE ? OR description LIKE ? OR target LIKE ?
		ORDER BY
			CASE WHEN name LIKE ? THEN 0 ELSE 1 END,
			CASE WHEN name LIKE ? THEN 0 ELSE 1 END,
			name COLLATE NOCASE ASC
		LIMIT ?
	`
	rows, err := database.Query(sqlQuery, searchTerm, searchTerm, searchTerm, prefixTerm, searchTerm, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to search launchers: %w", err)
	}
	defer rows.Close()

	var list []model.Launcher
	for rows.Next() {
		var l model.Launcher
		if err := rows.Scan(
			&l.ID, &l.Name, &l.Target, &l.Type, &l.Description, &l.CreatedAt, &l.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("failed to scan launcher row: %w", err)
		}
		list = append(list, l)
	}
	return list, rows.Err()
}
