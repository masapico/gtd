package handler

import (
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gtd/internal/db"
	"gtd/internal/model"
	"gtd/internal/smartadd"
)

// ItemDetailData は右ペイン（インスペクタ）描画用のデータモデルです
type ItemDetailData struct {
	Item        *model.Item
	AllProjects []model.Project
	AllContexts []model.Context
	// WaitingPeople は過去に Waiting For の相手として入力した名前（相手欄の入力候補）
	WaitingPeople []string
}

// CreateItem は新規アイテムを作成します（Quick Capture、Projectビュー、レビュー画面）
func (h *Handler) CreateItem(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	rawTitle := strings.TrimSpace(r.FormValue("title"))
	if rawTitle == "" {
		http.Error(w, "Title is required", http.StatusBadRequest)
		return
	}

	// Smart Add 構文解析 (^期日, #コンテキスト)
	parsed := smartadd.Parse(rawTitle, time.Now())
	title := parsed.CleanTitle
	if title == "" {
		title = rawTitle
	}

	status := r.FormValue("status")
	if status == "" {
		status = "inbox"
	}
	// @相手 の指定があれば Waiting For として登録する
	if parsed.WaitingOn != "" {
		status = "waiting"
	}

	var pID *int64
	if pidStr := r.FormValue("project_id"); pidStr != "" {
		if id, err := strconv.ParseInt(pidStr, 10, 64); err == nil && id > 0 {
			pID = &id
		}
	}

	// +プロジェクト: 進行中プロジェクトに一致すればそのプロジェクトの Next として登録する。
	// 一致しなければトークンをタイトルに戻し、通知で知らせる
	var projectName, projectNote string
	if parsed.ProjectRef != "" && pID == nil {
		projects, _ := db.GetProjects(h.DB, "active")
		if p, ambiguous := matchProject(projects, parsed.ProjectRef); p != nil {
			pID = &p.ID
			projectName = p.Name
			if status == "inbox" {
				status = "next"
			}
		} else {
			title = strings.TrimSpace(title + " " + parsed.ProjectTok)
			if ambiguous {
				projectNote = "「" + parsed.ProjectRef + "」に一致するプロジェクトが複数あります"
			} else {
				projectNote = "プロジェクト「" + parsed.ProjectRef + "」が見つかりません"
			}
		}
	}

	dueDate := r.FormValue("due_date")
	var pDueDate *string
	if dueDate != "" {
		pDueDate = &dueDate
	} else if parsed.DueDate != nil {
		pDueDate = parsed.DueDate
	}

	startDate := r.FormValue("start_date")
	var pStartDate *string
	if startDate != "" {
		pStartDate = &startDate
	} else if parsed.StartDate != nil {
		pStartDate = parsed.StartDate
	}

	recurrence := r.FormValue("recurrence")
	if recurrence == "" {
		recurrence = "none"
	}

	// 解析されたContextタグを取得または自動作成
	var itemContexts []model.Context
	for _, ctxName := range parsed.Contexts {
		c, err := db.FindOrCreateContext(h.DB, ctxName)
		if err == nil && c != nil {
			itemContexts = append(itemContexts, *c)
		}
	}

	item := &model.Item{
		ProjectID:  pID,
		Title:      title,
		Body:       r.FormValue("body"),
		Status:     status,
		StartDate:  pStartDate,
		DueDate:    pDueDate,
		Recurrence: recurrence,
		Contexts:   itemContexts,
		WaitingOn:  parsed.WaitingOn,
	}

	id, err := db.CreateItem(h.DB, item)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	item.ProjectName = projectName

	// 画面全体の各ペインへ再読み込みイベントを発火し、Smart Add の解釈結果を「開く」付きの通知で知らせる
	msg := captureToastMessage(item)
	if projectNote != "" {
		msg += "（" + projectNote + "）"
	}
	h.TriggerJSON(w, map[string]any{
		"itemChanged":    true,
		"contextChanged": true,
		"itemCaptured": map[string]any{
			"id":      id,
			"message": url.QueryEscape(msg),
		},
	})
	w.WriteHeader(http.StatusOK)
}

// captureToastMessage は登録結果（ステータス・タイトル・Context・日付）を1行の通知文にまとめます
func captureToastMessage(item *model.Item) string {
	parts := []string{item.StatusLabel() + " に追加: " + item.Title}
	if item.WaitingOn != "" {
		parts = append(parts, "相手 "+item.WaitingOn)
	}
	if item.ProjectName != "" {
		parts = append(parts, "プロジェクト "+item.ProjectName)
	}
	for _, c := range item.Contexts {
		parts = append(parts, c.Name)
	}
	if d := item.FormattedDueDate(); d != "" {
		parts = append(parts, "期日 "+monthDay(d))
	}
	if d := item.FormattedStartDate(); d != "" {
		parts = append(parts, "開始 "+monthDay(d))
	}
	return strings.Join(parts, " · ")
}

// matchProject は Smart Add の +名前 に一致するプロジェクトを返します。
// 名前の完全一致（大文字小文字を区別しない）を優先し、なければ前方一致がちょうど 1 件のときに返します。
// 前方一致が複数あれば nil と ambiguous=true を返します。
func matchProject(projects []model.Project, ref string) (p *model.Project, ambiguous bool) {
	ref = strings.ToLower(strings.TrimSpace(ref))
	if ref == "" {
		return nil, false
	}
	var prefix []*model.Project
	for i := range projects {
		name := strings.ToLower(projects[i].Name)
		if name == ref {
			return &projects[i], false
		}
		if strings.HasPrefix(name, ref) {
			prefix = append(prefix, &projects[i])
		}
	}
	if len(prefix) == 1 {
		return prefix[0], false
	}
	return nil, len(prefix) > 1
}

// monthDay は YYYY-MM-DD を M/D 表記に変換します（解析できない場合はそのまま返す）
func monthDay(date string) string {
	t, err := time.Parse("2006-01-02", date)
	if err != nil {
		return date
	}
	return t.Format("1/2")
}

// GetItemDetail は右ペイン（インスペクタ）にアイテムの詳細情報を描画します
func (h *Handler) GetItemDetail(w http.ResponseWriter, r *http.Request) {
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid item ID", http.StatusBadRequest)
		return
	}

	item, err := db.GetItemByID(h.DB, id)
	if err != nil {
		http.Error(w, "Item not found", http.StatusNotFound)
		return
	}

	allProjects, _ := db.GetProjects(h.DB, "")
	allContexts, _ := db.GetContexts(h.DB)

	data := ItemDetailData{
		Item:        item,
		AllProjects: allProjects,
		AllContexts: allContexts,
	}
	if item.Status == "waiting" {
		data.WaitingPeople, _ = db.GetWaitingPeople(h.DB, 50)
	}

	h.Render(w, "item_detail.html", data)
}

// UpdateItem は右ペインからの自動保存（タイピング停止後・変更後）を処理します
func (h *Handler) UpdateItem(w http.ResponseWriter, r *http.Request) {
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid item ID", http.StatusBadRequest)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	title := strings.TrimSpace(r.FormValue("title"))
	if title == "" {
		title = "（タイトルなし）"
	}

	var pDueDate *string
	if d := r.FormValue("due_date"); d != "" {
		pDueDate = &d
	}

	var pStartDate *string
	if s := r.FormValue("start_date"); s != "" {
		pStartDate = &s
	}

	// Smart Add 構文解析 (^期日, ~開始日, #コンテキスト)。入力途中で自動保存されるため、
	// @相手・+プロジェクトは解釈しない（相手欄・プロジェクト欄で設定する）
	parsed := smartadd.ParseWith(title, time.Now(), smartadd.Options{})
	syntaxDetected := false
	if parsed.CleanTitle != title || len(parsed.Contexts) > 0 || (parsed.DueDate != nil && (pDueDate == nil || *pDueDate != *parsed.DueDate)) || (parsed.StartDate != nil && (pStartDate == nil || *pStartDate != *parsed.StartDate)) {
		syntaxDetected = true
		title = parsed.CleanTitle
		if title == "" {
			title = "（タイトルなし）"
		}
		if parsed.StartDate != nil {
			pStartDate = parsed.StartDate
		}
		if parsed.DueDate != nil {
			pDueDate = parsed.DueDate
		}
		for _, ctxName := range parsed.Contexts {
			c, err := db.FindOrCreateContext(h.DB, ctxName)
			if err == nil && c != nil {
				_, _ = h.DB.Exec("INSERT OR IGNORE INTO item_contexts (item_id, context_id) VALUES (?, ?)", id, c.ID)
			}
		}
	}

	var pID *int64
	if pidStr := r.FormValue("project_id"); pidStr != "" {
		if pid, err := strconv.ParseInt(pidStr, 10, 64); err == nil && pid > 0 {
			pID = &pid
		}
	}

	recurrence := r.FormValue("recurrence")
	if recurrence == "" {
		recurrence = "none"
	}

	status := r.FormValue("status")
	if status == "" {
		status = "inbox"
	}

	_, waitingOnSet := r.Form["waiting_on"]
	waitingOn := r.FormValue("waiting_on")

	item := &model.Item{
		ID:           id,
		ProjectID:    pID,
		Title:        title,
		Body:         r.FormValue("body"),
		Status:       status,
		StartDate:    pStartDate,
		DueDate:      pDueDate,
		Recurrence:   recurrence,
		WaitingOn:    waitingOn,
		WaitingOnSet: waitingOnSet,
	}

	if err := db.UpdateItem(h.DB, item); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// 変更を中央リストやサイドバーに同期
	if syntaxDetected {
		h.Trigger(w, "itemChanged", "contextChanged", "itemDetailRefresh")
	} else {
		h.Trigger(w, "itemChanged")
	}
	w.WriteHeader(http.StatusOK)
}

// UpdateItemStatus はステータスを即時変更します（完了チェックボックスやステータスボタン）
func (h *Handler) UpdateItemStatus(w http.ResponseWriter, r *http.Request) {
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid item ID", http.StatusBadRequest)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	newStatus := r.FormValue("status")
	if newStatus == "" {
		http.Error(w, "Status is required", http.StatusBadRequest)
		return
	}

	prev, err := db.GetItemByID(h.DB, id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	// Inbox 処理モードでは、振り分けと同時に移動先プロジェクト・待っている相手も指定できる
	if pidStr := r.FormValue("project_id"); pidStr != "" {
		pid, err := strconv.ParseInt(pidStr, 10, 64)
		if err != nil || pid <= 0 {
			http.Error(w, "Invalid project ID", http.StatusBadRequest)
			return
		}
		if err := db.AssignItemToProject(h.DB, id, pid); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}
	if _, ok := r.Form["waiting_on"]; ok && newStatus == "waiting" {
		if err := db.SetWaitingOn(h.DB, id, r.FormValue("waiting_on")); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}

	updated, err := db.UpdateItemStatus(h.DB, id, newStatus)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// "undone" は完了前のステータスに解決されるので、以降は実際に設定した値を使う
	newStatus = updated.Status

	events := map[string]any{"itemChanged": true}
	if prev.Status != newStatus {
		// クライアント側の「元に戻す」Snackbar 用に変更前ステータスを通知
		events["itemStatusChanged"] = map[string]any{
			"id":        id,
			"title":     prev.Title,
			"prev":      prev.Status,
			"status":    newStatus,
			"recurring": newStatus == "done" && prev.Recurrence != "" && prev.Recurrence != "none",
		}
	}
	h.TriggerJSON(w, events)
	// 詳細ペインを最新データで再描画
	h.GetItemDetail(w, r)
}

// ToggleItemContext はアイテムへのContextタグをトグルします
func (h *Handler) ToggleItemContext(w http.ResponseWriter, r *http.Request) {
	itemIDStr := r.PathValue("id")
	itemID, err := strconv.ParseInt(itemIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid item ID", http.StatusBadRequest)
		return
	}

	ctxIDStr := r.PathValue("contextId")
	ctxID, err := strconv.ParseInt(ctxIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid context ID", http.StatusBadRequest)
		return
	}

	if err := db.ToggleItemContext(h.DB, itemID, ctxID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	h.Trigger(w, "itemChanged", "contextChanged")
	// 詳細ペインを再描画
	h.GetItemDetail(w, r)
}

// DeleteItem はアイテムを削除します
func (h *Handler) DeleteItem(w http.ResponseWriter, r *http.Request) {
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid item ID", http.StatusBadRequest)
		return
	}

	// 紐づく添付ファイル（画像実体）を削除前にクリーンアップ
	if attachments, err := db.GetAttachmentsByItemID(h.DB, id); err == nil {
		for _, att := range attachments {
			if att.Type == "image" && att.Target != "" {
				filePath := filepath.Join(h.ImagesDir, filepath.Base(att.Target))
				_ = os.Remove(filePath)
			}
		}
	}

	if err := db.DeleteItem(h.DB, id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	h.Trigger(w, "itemChanged")
	w.WriteHeader(http.StatusOK)
}

// MoveItem はタスクの順序を上(up)または下(down)へ移動させます
func (h *Handler) MoveItem(w http.ResponseWriter, r *http.Request) {
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid item ID", http.StatusBadRequest)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	dir := r.FormValue("dir")
	if dir == "" {
		dir = r.URL.Query().Get("dir")
	}
	if dir != "up" && dir != "down" {
		http.Error(w, "Invalid direction (must be 'up' or 'down')", http.StatusBadRequest)
		return
	}

	if err := db.MoveItem(h.DB, id, dir); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	h.Trigger(w, "itemChanged")
	w.WriteHeader(http.StatusOK)
}

// CreateContext は新しいContextタグを追加します
func (h *Handler) CreateContext(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		http.Error(w, "Name is required", http.StatusBadRequest)
		return
	}

	_, err := db.CreateContext(h.DB, name)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	h.Trigger(w, "contextChanged", "itemChanged")
	w.WriteHeader(http.StatusOK)
}

// UpdateContext はContextタグの名前を変更します
func (h *Handler) UpdateContext(w http.ResponseWriter, r *http.Request) {
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid context ID", http.StatusBadRequest)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		http.Error(w, "Name is required", http.StatusBadRequest)
		return
	}

	if err := db.UpdateContext(h.DB, id, name); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	h.Trigger(w, "contextChanged", "itemChanged")
	w.WriteHeader(http.StatusOK)
}

// DeleteContext はContextタグを削除します
func (h *Handler) DeleteContext(w http.ResponseWriter, r *http.Request) {
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid context ID", http.StatusBadRequest)
		return
	}

	if err := db.DeleteContext(h.DB, id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	h.Trigger(w, "contextChanged", "itemChanged")
	w.WriteHeader(http.StatusOK)
}
