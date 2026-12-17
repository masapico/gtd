package handler

import (
	"net/http"
	"strconv"
	"strings"

	"gtd/internal/db"
	"gtd/internal/model"
)

// ProcessData は Inbox 処理モード（Inbox を 1 件ずつ GTD の判断フローで振り分ける画面）の描画データです
type ProcessData struct {
	Item          *model.Item // 振り分ける 1 件（nil なら Inbox Zero）
	Remaining     int         // 振り分けが済んでいない件数（表示中の 1 件を含む）
	Skipped       []int64     // 「あとで」で飛ばしたアイテム（次の取得で除く）
	SkipParam     string      // Skipped をカンマ区切りにした値（次の取得のクエリに使う）
	WrappedAround bool        // 飛ばしたものしか残っていないため、先頭に戻ったか
	Contexts      []model.Context
	Projects      []model.Project
	WaitingPeople []string
	InReview      bool // 週次レビューの「Inbox」ステップの中で表示しているか
}

// ProcessView は Inbox 処理モードを描画します（GET /views/process?skip=1,2&exclude=3）。
//   - skip: 「あとで」で飛ばしたアイテム。ほかに残っていなければもう一周する
//   - exclude: 削除の取り消し待ちのアイテム。表示も件数への算入もしない
//   - review=1: 週次レビューの「Inbox」ステップとして、レビュー画面ごと返す
func (h *Handler) ProcessView(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("review") == "1" {
		h.renderReviewStep(w, r, "inbox")
		return
	}
	data := h.buildProcessData(parseIDList(q.Get("skip")), parseIDList(q.Get("exclude")))
	h.PushURL(w, r, "/?view=process")
	h.Render(w, "process_item.html", data)
}

// buildProcessData は Inbox の先頭（作成順）から、skip にも exclude にも含まれない 1 件を選びます
func (h *Handler) buildProcessData(skip, exclude []int64) ProcessData {
	all, _ := db.GetInboxItems(h.DB)
	excluded := make(map[int64]bool, len(exclude))
	for _, id := range exclude {
		excluded[id] = true
	}
	var inbox []model.Item
	for _, it := range all {
		if !excluded[it.ID] {
			inbox = append(inbox, it)
		}
	}

	skipped := make(map[int64]bool, len(skip))
	for _, id := range skip {
		skipped[id] = true
	}

	data := ProcessData{}
	var candidates []model.Item
	for _, it := range inbox {
		if skipped[it.ID] {
			data.Skipped = append(data.Skipped, it.ID) // 振り分け済み・削除済みのものは落とす
		} else {
			candidates = append(candidates, it)
		}
	}
	// 飛ばしたものしか残っていなければ、もう一周する
	if len(candidates) == 0 && len(inbox) > 0 {
		candidates = inbox
		data.Skipped = nil
		data.WrappedAround = true
	}
	data.Remaining = len(inbox)

	if len(candidates) > 0 {
		// 一覧用の取得には添付が含まれないため、詳細を取り直す
		if it, err := db.GetItemByID(h.DB, candidates[0].ID); err == nil {
			data.Item = it
		}
	}
	if data.Item != nil {
		data.Contexts, _ = db.GetContexts(h.DB)
		data.Projects, _ = db.GetProjects(h.DB, "active")
		data.WaitingPeople, _ = db.GetWaitingPeople(h.DB, 50)
	}

	ids := make([]string, len(data.Skipped))
	for i, id := range data.Skipped {
		ids[i] = strconv.FormatInt(id, 10)
	}
	data.SkipParam = strings.Join(ids, ",")
	return data
}

// parseIDList はカンマ区切りの ID 列を解析します（解析できない要素は無視する）
func parseIDList(s string) []int64 {
	var ids []int64
	for part := range strings.SplitSeq(s, ",") {
		if id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	return ids
}
