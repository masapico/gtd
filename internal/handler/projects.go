package handler

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"gtd/internal/db"
	"gtd/internal/model"
)

// CreateProject は新規プロジェクトを作成します
func (h *Handler) CreateProject(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		http.Error(w, "Project name is required", http.StatusBadRequest)
		return
	}

	pType := r.FormValue("type")
	if pType != "sequential" {
		pType = "parallel"
	}

	p := &model.Project{
		Name:        name,
		Description: strings.TrimSpace(r.FormValue("description")),
		Status:      "active",
		Type:        pType,
	}

	_, err := db.CreateProject(h.DB, p)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	h.Trigger(w, "projectChanged", "itemChanged")
	w.WriteHeader(http.StatusOK)
}

// ConvertItemToProject はアイテムをプロジェクトに昇格させます（詳細ペイン・Inbox 処理モードの「プロジェクト化」）。
// フォームの first_action があれば、それを最初の Next Action として作ります。
// クライアントには itemPromoted イベントで、開くプロジェクトと詳細ペインに出すアイテムを知らせます。
func (h *Handler) ConvertItemToProject(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid item ID", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	projectID, firstActionID, kept, err := db.ConvertItemToProject(h.DB, id, r.FormValue("first_action"))
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "Item not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// 詳細ペインには最初の Next Action、なければ資料として残した元のアイテムを出す（どちらもなければ閉じる）
	openItemID := firstActionID
	if openItemID == 0 && kept {
		openItemID = id
	}
	msg := "プロジェクトを作成しました"
	if firstActionID == 0 {
		msg += "。最初の Next Action を追加してください"
	}
	h.TriggerJSON(w, map[string]any{
		"projectChanged": true,
		"itemChanged":    true,
		"itemPromoted": map[string]any{
			"projectId":  projectID,
			"openItemId": openItemID,
		},
		"showToast": url.QueryEscape(msg),
	})
	w.WriteHeader(http.StatusOK)
}

// UpdateProject はプロジェクトの名前や説明を更新します
func (h *Handler) UpdateProject(w http.ResponseWriter, r *http.Request) {
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid project ID", http.StatusBadRequest)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	name := strings.TrimSpace(r.FormValue("name"))
	if name == "" {
		http.Error(w, "Project name is required", http.StatusBadRequest)
		return
	}

	existing, err := db.GetProjectByID(h.DB, id)
	if err != nil {
		http.Error(w, "Project not found", http.StatusNotFound)
		return
	}

	status := strings.TrimSpace(r.FormValue("status"))
	if status == "" {
		status = existing.Status
	}

	desc := existing.Description
	if r.Form.Has("description") {
		desc = strings.TrimSpace(r.FormValue("description"))
	}

	p := &model.Project{
		ID:          id,
		Name:        name,
		Description: desc,
		Status:      status,
	}

	if err := db.UpdateProject(h.DB, p); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	h.Trigger(w, "projectChanged", "itemChanged")
	w.WriteHeader(http.StatusOK)
}

// UpdateProjectStatus はプロジェクトのステータス（active, someday, done）を変更します
func (h *Handler) UpdateProjectStatus(w http.ResponseWriter, r *http.Request) {
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid project ID", http.StatusBadRequest)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	status := r.FormValue("status")
	if status == "" {
		http.Error(w, "Status is required", http.StatusBadRequest)
		return
	}

	if err := db.UpdateProjectStatus(h.DB, id, status); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	h.Trigger(w, "projectChanged", "itemChanged")
	w.WriteHeader(http.StatusOK)
}

// UpdateProjectType はプロジェクトの実行種別（parallel または sequential）を変更します
func (h *Handler) UpdateProjectType(w http.ResponseWriter, r *http.Request) {
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid project ID", http.StatusBadRequest)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	projectType := r.FormValue("type")
	if projectType != "parallel" && projectType != "sequential" {
		http.Error(w, "Invalid project type (must be 'parallel' or 'sequential')", http.StatusBadRequest)
		return
	}

	if err := db.UpdateProjectType(h.DB, id, projectType); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	h.Trigger(w, "projectChanged", "itemChanged")
	w.WriteHeader(http.StatusOK)
}

// ReorderProjectItems はプロジェクト内の 1 セクションを、ids（カンマ区切り）の順に並べ替えます（ドラッグ＆ドロップ用）
func (h *Handler) ReorderProjectItems(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid project ID", http.StatusBadRequest)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	var ids []int64
	for s := range strings.SplitSeq(r.FormValue("ids"), ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		itemID, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			http.Error(w, "Invalid item ID: "+s, http.StatusBadRequest)
			return
		}
		ids = append(ids, itemID)
	}

	if err := db.ReorderItems(h.DB, id, ids); err != nil {
		switch {
		case errors.Is(err, db.ErrInvalidReorder):
			http.Error(w, err.Error(), http.StatusBadRequest)
		case errors.Is(err, sql.ErrNoRows):
			http.Error(w, "Project not found", http.StatusNotFound)
		default:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}

	h.Trigger(w, "itemChanged")
	w.WriteHeader(http.StatusOK)
}

// DeleteProject はプロジェクトを削除します
func (h *Handler) DeleteProject(w http.ResponseWriter, r *http.Request) {
	idStr := r.PathValue("id")
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid project ID", http.StatusBadRequest)
		return
	}

	if err := db.DeleteProject(h.DB, id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	h.Trigger(w, "projectChanged", "itemChanged")
	w.WriteHeader(http.StatusOK)
}
