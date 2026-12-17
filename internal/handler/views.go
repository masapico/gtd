package handler

import (
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"gtd/internal/db"
	"gtd/internal/model"
)

// IndexData はトップ画面描画用のデータモデルです
type IndexData struct {
	Sidebar  SidebarData
	ItemList ItemListData
	Review   *ReviewData  // 週次レビューを直接開いた場合のみ設定（中央ペインに一覧の代わりに描画）
	Process  *ProcessData // Inbox 処理モードを直接開いた場合のみ設定
}

// SidebarData はサイドバー描画用のデータモデルです
type SidebarData struct {
	ActiveView string
	Counts     model.SidebarCounts
	Projects   []model.Project
	Contexts   []model.Context
	SelectedID int64
}

// ItemListData は中央リスト描画用のデータモデルです
type ItemListData struct {
	View              string
	Title             string
	Description       string
	Items             []model.Item
	ScheduledSections []model.ScheduledSection
	ProjectSections   []model.ProjectSection
	DoneSections      []model.DoneSection
	ContextSections   []model.ContextSection // Next Actions の「すべて」表示でのコンテキスト別まとめ
	DoneHasMore       bool                   // Done ビューで表示上限より古い完了済みが残っているか
	DoneNextLimit     int                    // 「さらに表示」で指定する表示上限
	Limit             int                    // URL で指定された表示上限（既定値なら 0）
	ProjectStats      model.ProjectStats
	ItemStatusFilter  string
	Contexts          []model.Context
	CurrentProject    *model.Project
	CurrentContext    *model.Context
	ProjectID         *int64
	ContextID         *int64
	Search            string
	Projects          []model.Project
	ProjectStatus     string
	Counts            model.SidebarCounts
}

func (h *Handler) buildSidebarData(view string, selectedProjectID int64) SidebarData {
	counts, _ := db.GetSidebarCounts(h.DB)
	projects, _ := db.GetProjects(h.DB, "active")
	contexts, _ := db.GetContexts(h.DB)

	return SidebarData{
		ActiveView: view,
		Counts:     counts,
		Projects:   projects,
		Contexts:   contexts,
		SelectedID: selectedProjectID,
	}
}

func (h *Handler) buildItemListData(view string, pID *int64, cID *int64, search string, projectStatus string, itemStatusFilter string, limit int) (ItemListData, error) {
	if view == "" {
		view = "inbox"
	}
	if pID != nil {
		view = "project"
	}

	counts, _ := db.GetSidebarCounts(h.DB)
	contexts, _ := db.GetContexts(h.DB)

	var items []model.Item
	var err error
	var projects []model.Project

	if view == "projects" {
		if projectStatus == "" {
			projectStatus = "all"
		}
		statusQuery := projectStatus
		if projectStatus == "all" {
			statusQuery = ""
		}
		projects, err = db.GetProjects(h.DB, statusQuery)
		if err != nil {
			return ItemListData{}, err
		}
	} else {
		filter := model.ItemFilter{
			View:      view,
			ProjectID: pID,
			ContextID: cID,
			Search:    search,
		}
		if view == "done" {
			// 1 件多く取得して、続きがあるか判定する
			filter.Limit = doneLimit(limit) + 1
		}
		items, err = db.GetItems(h.DB, filter)
		if err != nil {
			return ItemListData{}, err
		}
	}

	var doneHasMore bool
	if view == "done" && len(items) > doneLimit(limit) {
		doneHasMore = true
		items = items[:doneLimit(limit)]
	}

	var currentProject *model.Project
	if pID != nil {
		currentProject, _ = db.GetProjectByID(h.DB, *pID)
	}

	var currentContext *model.Context
	if cID != nil {
		for _, c := range contexts {
			if c.ID == *cID {
				currentContext = &c
				break
			}
		}
	}

	// 表示タイトル
	title := "Inbox"
	description := "頭の中にあるものをすべて書き出す場所。判断は後から行います。"
	var scheduledSections []model.ScheduledSection
	var projectSections []model.ProjectSection
	var projectStats model.ProjectStats
	var doneSections []model.DoneSection
	var contextSections []model.ContextSection

	switch view {
	case "next":
		title = "Next Actions"
		description = "今すぐ、または次に実行可能な具体的行動。"
		if cID == nil && search == "" {
			contextSections = groupItemsByContext(items, contexts)
		}
	case "scheduled":
		title = "Scheduled"
		description = "期日があるタスクおよび指定日待ちの行動を時系列で把握します。"

		now := time.Now().In(time.Local)
		todayStr := now.Format("2006-01-02")
		tomorrowStr := now.AddDate(0, 0, 1).Format("2006-01-02")
		weekLaterStr := now.AddDate(0, 0, 7).Format("2006-01-02")

		var overdueItems, todayItems, tomorrowItems, weekItems, laterItems, deferredItems []model.Item

		for _, it := range items {
			due := it.FormattedDueDate()
			if due != "" {
				if due < todayStr {
					overdueItems = append(overdueItems, it)
				} else if due == todayStr {
					todayItems = append(todayItems, it)
				} else if due == tomorrowStr {
					tomorrowItems = append(tomorrowItems, it)
				} else if due <= weekLaterStr {
					weekItems = append(weekItems, it)
				} else {
					laterItems = append(laterItems, it)
				}
			} else if it.IsDeferred() {
				deferredItems = append(deferredItems, it)
			}
		}

		if len(overdueItems) > 0 {
			scheduledSections = append(scheduledSections, model.ScheduledSection{
				ID:         "overdue",
				Title:      "期限超過",
				Badge:      fmt.Sprintf("%d件", len(overdueItems)),
				BadgeClass: "badge-alert",
				Items:      overdueItems,
			})
		}
		// 今日枠は常に表示
		scheduledSections = append(scheduledSections, model.ScheduledSection{
			ID:         "today",
			Title:      "今日",
			Badge:      fmt.Sprintf("%d件", len(todayItems)),
			BadgeClass: "badge-today",
			Items:      todayItems,
		})
		if len(tomorrowItems) > 0 {
			scheduledSections = append(scheduledSections, model.ScheduledSection{
				ID:         "tomorrow",
				Title:      "明日",
				Badge:      fmt.Sprintf("%d件", len(tomorrowItems)),
				BadgeClass: "",
				Items:      tomorrowItems,
			})
		}
		if len(weekItems) > 0 {
			scheduledSections = append(scheduledSections, model.ScheduledSection{
				ID:         "week",
				Title:      "直近7日間",
				Badge:      fmt.Sprintf("%d件", len(weekItems)),
				BadgeClass: "",
				Items:      weekItems,
			})
		}
		if len(laterItems) > 0 {
			scheduledSections = append(scheduledSections, model.ScheduledSection{
				ID:         "later",
				Title:      "今後 (8日以降)",
				Badge:      fmt.Sprintf("%d件", len(laterItems)),
				BadgeClass: "",
				Items:      laterItems,
			})
		}
		if len(deferredItems) > 0 {
			scheduledSections = append(scheduledSections, model.ScheduledSection{
				ID:         "deferred",
				Title:      "開始待ち",
				Badge:      fmt.Sprintf("%d件", len(deferredItems)),
				BadgeClass: "",
				Items:      deferredItems,
			})
		}
	case "waiting":
		title = "Waiting For"
		description = "誰かの返信や成果物待ちのタスク。"
	case "someday":
		title = "Someday"
		description = "いつかやりたいこと、将来のアイデア、保留項目。"
	case "reference":
		title = "Reference"
		description = "行動を伴わない資料・メモ・保管情報。"
	case "done":
		title = "Done"
		description = "完了したタスクの記録・業務履歴。"
		doneSections = groupDoneItems(items, time.Now())
	case "project":
		if currentProject != nil {
			title = currentProject.Name
			description = currentProject.Description
		} else {
			title = "Projects"
			description = "複数の行動を要するゴール。"
		}

		// ステータス別アイテムの厳密な分類（InboxやReferenceを混同させない）
		var inboxItems, nextItems, waitingItems, somedayItems, referenceItems, doneItems []model.Item
		availableCount := 0
		blockedCount := 0

		for _, it := range items {
			switch it.Status {
			case "inbox":
				inboxItems = append(inboxItems, it)
			case "next":
				nextItems = append(nextItems, it)
				if !it.IsBlocked {
					availableCount++
				} else {
					blockedCount++
				}
			case "waiting":
				waitingItems = append(waitingItems, it)
				if it.IsBlocked {
					blockedCount++
				}
			case "someday":
				somedayItems = append(somedayItems, it)
			case "reference":
				referenceItems = append(referenceItems, it)
			case "done":
				doneItems = append(doneItems, it)
			default:
				inboxItems = append(inboxItems, it)
			}
		}

		isSeq := currentProject != nil && currentProject.IsSequential()

		// 順次プロジェクトの場合、nextとwaitingを統合したステップ列を作成し、ステップ番号を付与
		var sequentialSteps []model.Item
		if isSeq {
			for _, it := range items {
				if it.Status == "next" || it.Status == "waiting" {
					it.StepNo = len(sequentialSteps) + 1
					sequentialSteps = append(sequentialSteps, it)
				}
			}
		}

		totalCount := len(items)
		doneCount := len(doneItems)
		// 進捗率は実行対象（Done, Next, Waiting, Inbox）を基準に算出（保留アイデアや資料メモは分母から除外）
		actionableTotal := doneCount + len(nextItems) + len(waitingItems) + len(inboxItems)
		progress := 0
		if actionableTotal > 0 {
			progress = int(math.Round(float64(doneCount) / float64(actionableTotal) * 100.0))
		}

		isStalled := (currentProject != nil && currentProject.Status == "active" && availableCount == 0 && len(waitingItems) == 0)
		isWaitingOnly := (currentProject != nil && currentProject.Status == "active" && availableCount == 0 && len(waitingItems) > 0)

		projectStats = model.ProjectStats{
			TotalCount:     totalCount,
			DoneCount:      doneCount,
			NextCount:      len(nextItems),
			WaitingCount:   len(waitingItems),
			SomedayCount:   len(somedayItems),
			ReferenceCount: len(referenceItems),
			InboxCount:     len(inboxItems),
			AvailableCount: availableCount,
			BlockedCount:   blockedCount,
			Progress:       progress,
			IsStalled:      isStalled,
			IsWaitingOnly:  isWaitingOnly,
		}

		// 1. Inbox セクション（未整理のタスクがある場合のみ表示、要仕分け）
		if len(inboxItems) > 0 && (itemStatusFilter == "" || itemStatusFilter == "all" || itemStatusFilter == "inbox") {
			projectSections = append(projectSections, model.ProjectSection{
				ID:             "inbox",
				Title:          "未整理 (Inbox)",
				Icon:           "inbox",
				BadgeClass:     "badge-inbox",
				Items:          inboxItems,
				Count:          len(inboxItems),
				Collapsed:      false,
				AddPlaceholder: "+ プロジェクト用Inboxメモを追加...",
			})
		}

		// 2. メイン実行セクション（順次プロジェクトなら統合ステップ、並列ならNextとWaitingを別セクション）
		if isSeq {
			if itemStatusFilter == "" || itemStatusFilter == "all" || itemStatusFilter == "next" || itemStatusFilter == "waiting" {
				projectSections = append(projectSections, model.ProjectSection{
					ID:             "sequential_steps",
					Title:          "ステップ (順次実行)",
					Icon:           "sequential",
					BadgeClass:     "badge-next",
					Items:          sequentialSteps,
					Count:          len(sequentialSteps),
					Collapsed:      false,
					AddPlaceholder: "+ 次のステップを追加...",
					Sequential:     true,
				})
			}
		} else {
			if itemStatusFilter == "" || itemStatusFilter == "all" || itemStatusFilter == "next" {
				projectSections = append(projectSections, model.ProjectSection{
					ID:             "next",
					Title:          "Next Actions",
					Icon:           "next",
					BadgeClass:     "badge-next",
					Items:          nextItems,
					Count:          len(nextItems),
					Collapsed:      false,
					AddPlaceholder: "+ このプロジェクトのNext Actionを追加...",
				})
			}
			if itemStatusFilter == "" || itemStatusFilter == "all" || itemStatusFilter == "waiting" {
				projectSections = append(projectSections, model.ProjectSection{
					ID:             "waiting",
					Title:          "Waiting For",
					Icon:           "waiting",
					BadgeClass:     "badge-waiting",
					Items:          waitingItems,
					Count:          len(waitingItems),
					Collapsed:      false,
					AddPlaceholder: "+ 連絡待ち・依頼中のタスクを追加...",
				})
			}
		}

		// 3. Someday / Ideas
		if itemStatusFilter == "" || itemStatusFilter == "all" || itemStatusFilter == "someday" {
			projectSections = append(projectSections, model.ProjectSection{
				ID:             "someday",
				Title:          "Someday",
				Icon:           "someday",
				BadgeClass:     "badge-someday",
				Items:          somedayItems,
				Count:          len(somedayItems),
				Collapsed:      false,
				AddPlaceholder: "+ 将来やるタスク・アイデアを追加...",
			})
		}

		// 4. References (資料・メモ)
		if (len(referenceItems) > 0 || itemStatusFilter == "reference") && (itemStatusFilter == "" || itemStatusFilter == "all" || itemStatusFilter == "reference") {
			projectSections = append(projectSections, model.ProjectSection{
				ID:             "reference",
				Title:          "Reference",
				Icon:           "reference",
				BadgeClass:     "badge-reference",
				Items:          referenceItems,
				Count:          len(referenceItems),
				Collapsed:      false,
				AddPlaceholder: "+ 参考資料・メモを追加...",
			})
		}

		// 5. 完了済み
		if itemStatusFilter == "" || itemStatusFilter == "all" || itemStatusFilter == "done" {
			projectSections = append(projectSections, model.ProjectSection{
				ID:             "done",
				Title:          "完了済み",
				Icon:           "done",
				BadgeClass:     "badge-done",
				Items:          doneItems,
				Count:          len(doneItems),
				Collapsed:      true, // 初期状態折りたたみ
				AddPlaceholder: "",
			})
		}
	case "projects":
		title = "プロジェクト管理・履歴"
		description = "進行中・保留中・完了済みの全プロジェクトの確認とステータス変更。"
	case "contexts":
		title = "Contexts 管理"
		description = "作業場所・状況・タグの確認、名前の変更、新規作成および削除。"
	}

	if currentContext != nil {
		title = title + " (" + currentContext.Name + ")"
	}

	return ItemListData{
		View:              view,
		Title:             title,
		Description:       description,
		Items:             items,
		ScheduledSections: scheduledSections,
		ProjectSections:   projectSections,
		DoneSections:      doneSections,
		ContextSections:   contextSections,
		DoneHasMore:       doneHasMore,
		DoneNextLimit:     doneLimit(limit) + doneDefaultLimit,
		Limit:             explicitLimit(limit),
		ProjectStats:      projectStats,
		ItemStatusFilter:  itemStatusFilter,
		Contexts:          contexts,
		CurrentProject:    currentProject,
		CurrentContext:    currentContext,
		ProjectID:         pID,
		ContextID:         cID,
		Search:            search,
		Projects:          projects,
		ProjectStatus:     projectStatus,
		Counts:            counts,
	}, nil
}

// doneDefaultLimit は Done ビューで一度に表示する件数です（「さらに表示」で同じ件数ずつ増やす）
const doneDefaultLimit = 100

// doneLimit は URL で指定された表示上限を正規化します（未指定・不正値は既定値）
func doneLimit(limit int) int {
	if limit <= 0 {
		return doneDefaultLimit
	}
	return limit
}

// explicitLimit は既定値と異なる表示上限だけを返します（一覧の再取得 URL に引き継ぐため）
func explicitLimit(limit int) int {
	if limit <= 0 || limit == doneDefaultLimit {
		return 0
	}
	return limit
}

// parseLimit はクエリパラメータ limit を読み取ります（不正値は 0）
func parseLimit(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("limit"))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// groupItemsByContext はアイテムをコンテキストの並び順（contexts の順）でまとめます。
// コンテキストが複数あるアイテムは最初のもの（名前順）に入れ、カードが重複しないようにします。
// コンテキストのないアイテムは最後の「コンテキストなし」にまとめます。各まとまり内の順序は items の順を保ちます。
func groupItemsByContext(items []model.Item, contexts []model.Context) []model.ContextSection {
	byID := make(map[int64][]model.Item)
	var none []model.Item
	for _, it := range items {
		if len(it.Contexts) == 0 {
			none = append(none, it)
			continue
		}
		cid := it.Contexts[0].ID
		byID[cid] = append(byID[cid], it)
	}

	var sections []model.ContextSection
	for _, c := range contexts {
		if group := byID[c.ID]; len(group) > 0 {
			sections = append(sections, model.ContextSection{Key: fmt.Sprintf("ctx-%d", c.ID), Title: c.Name, ContextID: c.ID, Items: group})
			delete(byID, c.ID)
		}
	}
	// contexts に含まれないコンテキスト（取得の行き違いなど）も落とさない
	for _, it := range items {
		if len(it.Contexts) > 0 {
			if group, ok := byID[it.Contexts[0].ID]; ok {
				c := it.Contexts[0]
				sections = append(sections, model.ContextSection{Key: fmt.Sprintf("ctx-%d", c.ID), Title: c.Name, ContextID: c.ID, Items: group})
				delete(byID, c.ID)
			}
		}
	}
	if len(none) > 0 {
		sections = append(sections, model.ContextSection{Key: "none", Title: "コンテキストなし", Items: none})
	}
	return sections
}

// groupDoneItems は完了日時の新しい順に並んだアイテムを、今日 / 昨日 / 今週 / 先週 / 月別に区切ります。
// 週は月曜始まり。完了日時が無い古いデータは更新日時で代用します。
func groupDoneItems(items []model.Item, now time.Time) []model.DoneSection {
	now = now.In(time.Local)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local)
	yesterday := today.AddDate(0, 0, -1)
	weekStart := today.AddDate(0, 0, -((int(today.Weekday()) + 6) % 7))
	lastWeekStart := weekStart.AddDate(0, 0, -7)

	var sections []model.DoneSection
	for _, it := range items {
		t := it.UpdatedAt
		if it.CompletedAt != nil {
			t = *it.CompletedAt
		}
		t = t.In(time.Local)

		var id, title string
		switch {
		case !t.Before(today):
			id, title = "today", "今日"
		case !t.Before(yesterday):
			id, title = "yesterday", "昨日"
		case !t.Before(weekStart):
			id, title = "this_week", "今週"
		case !t.Before(lastWeekStart):
			id, title = "last_week", "先週"
		default:
			id, title = t.Format("month-2006-01"), fmt.Sprintf("%d年%d月", t.Year(), int(t.Month()))
		}

		if n := len(sections); n > 0 && sections[n-1].ID == id {
			sections[n-1].Items = append(sections[n-1].Items, it)
			continue
		}
		sections = append(sections, model.DoneSection{ID: id, Title: title, Items: []model.Item{it}})
	}
	return sections
}

// ServeIndex は初回アクセス時の3ペイン全体レイアウトを描画します
func (h *Handler) ServeIndex(w http.ResponseWriter, r *http.Request) {
	view := r.URL.Query().Get("view")
	if view == "" {
		view = "inbox"
	}

	// 週次レビューを URL から直接開く（リロード・「戻る」での復元用）
	if view == "review" {
		review, err := h.buildReviewData(r, r.URL.Query().Get("step"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		h.Render(w, "layout.html", IndexData{
			Sidebar: h.buildSidebarData(view, 0),
			Review:  &review,
		})
		return
	}

	// Inbox 処理モードを URL から直接開く（サイドバーは Inbox を選択状態にする）
	if view == "process" {
		process := h.buildProcessData(parseIDList(r.URL.Query().Get("skip")), nil)
		h.Render(w, "layout.html", IndexData{
			Sidebar: h.buildSidebarData("inbox", 0),
			Process: &process,
		})
		return
	}

	var pID *int64
	var selectedID int64
	if pidStr := r.URL.Query().Get("project_id"); pidStr != "" {
		if id, err := strconv.ParseInt(pidStr, 10, 64); err == nil {
			pID = &id
			selectedID = id
		}
	}

	var cID *int64
	if cidStr := r.URL.Query().Get("context_id"); cidStr != "" {
		if id, err := strconv.ParseInt(cidStr, 10, 64); err == nil {
			cID = &id
		}
	}

	search := r.URL.Query().Get("search")
	projectStatus := r.URL.Query().Get("project_status")
	itemStatus := r.URL.Query().Get("item_status")

	sidebarData := h.buildSidebarData(view, selectedID)
	itemListData, err := h.buildItemListData(view, pID, cID, search, projectStatus, itemStatus, parseLimit(r))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	data := IndexData{
		Sidebar:  sidebarData,
		ItemList: itemListData,
	}

	h.Render(w, "layout.html", data)
}

// ServeSidebar はサイドバー（左ペイン）パーシャルを描画します
func (h *Handler) ServeSidebar(w http.ResponseWriter, r *http.Request) {
	view := r.URL.Query().Get("view")
	if view == "" {
		view = "inbox"
	}

	var selectedID int64
	if pidStr := r.URL.Query().Get("project_id"); pidStr != "" {
		selectedID, _ = strconv.ParseInt(pidStr, 10, 64)
	}

	data := h.buildSidebarData(view, selectedID)
	h.Render(w, "sidebar.html", data)
}

// ServeItemList は中央ペインのアイテム一覧パーシャルを描画します
func (h *Handler) ServeItemList(w http.ResponseWriter, r *http.Request) {
	view := r.URL.Query().Get("view")
	if view == "" {
		view = "inbox"
	}

	var pID *int64
	if pidStr := r.URL.Query().Get("project_id"); pidStr != "" {
		if id, err := strconv.ParseInt(pidStr, 10, 64); err == nil {
			pID = &id
		}
	}

	var cID *int64
	if cidStr := r.URL.Query().Get("context_id"); cidStr != "" {
		if id, err := strconv.ParseInt(cidStr, 10, 64); err == nil {
			cID = &id
		}
	}

	search := r.URL.Query().Get("search")
	projectStatus := r.URL.Query().Get("project_status")
	itemStatus := r.URL.Query().Get("item_status")

	data, err := h.buildItemListData(view, pID, cID, search, projectStatus, itemStatus, parseLimit(r))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	pagePath := "/"
	if r.URL.RawQuery != "" {
		pagePath += "?" + r.URL.RawQuery
	}
	h.PushURL(w, r, pagePath)

	h.Render(w, "item_list.html", data)
}
