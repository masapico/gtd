package handler

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"gtd/internal/db"
	"gtd/internal/model"
	"gtd/internal/smartadd"
)

// 週次レビュー（Get Clear → Get Current → Get Creative）のウィザード。
// ステップはスラッグで指定し（/review/step/{slug}）、URL は /?view=review&step={slug} に反映する。

// reviewStepDef は週次レビューの 1 ステップの定義です
type reviewStepDef struct {
	Slug        string
	Phase       string
	Label       string
	Title       string
	Description string
}

var reviewSteps = []reviewStepDef{
	{"sweep", "Get Clear", "洗い出し", "頭の中を空にする",
		"トリガーリストを上から眺めて、気になっていることを思いついた順にすべて書き出します。判断はあとで。ここでは捕捉するだけです。"},
	{"inbox", "Get Clear", "Inbox", "Inbox をゼロにする",
		"Inbox を 1 件ずつ「これは何か」「次の行動は何か」で振り分けます。"},
	{"calendar", "Get Current", "予定", "過去と今後の予定を確認する",
		"この 1 週間に終えたことと、期限切れ・今後 2 週間の期限と開始予定を見て、やり残しや準備が必要なことを書き出します。"},
	{"next", "Get Current", "Next Actions", "Next Actions を見直す",
		"終わったものは完了に、もうやらないものは削除や Someday に。長く残っているものは、本当に次の物理的な行動になっているか確かめます。"},
	{"waiting", "Get Current", "Waiting For", "Waiting For を見直す",
		"待っている相手と期間を確認し、催促が必要なものは Next Action にします。"},
	{"projects", "Get Current", "プロジェクト", "プロジェクトを 1 件ずつ点検する",
		"目指す結果、残っている行動、待っているもの、最近の進み具合を見て、すべてのプロジェクトに次の行動があるようにします。"},
	{"someday", "Get Creative", "Someday", "Someday を見直し、アイデアを出す",
		"今なら始められるものは Next Action やプロジェクトに。新しいアイデアも自由に書き留めます。"},
	{"summary", "完了", "サマリー", "週次レビューの完了",
		"今週の成果を確認して、レビューを完了として記録します。"},
}

// legacyReviewSteps は旧 URL（step=1/2/3）のステップ番号を新しいスラッグに置き換えます
var legacyReviewSteps = map[string]string{"1": "sweep", "2": "projects", "3": "someday"}

// findReviewStep はスラッグ（旧番号を含む）に対応するステップの位置を返します。不明なら先頭です。
func findReviewStep(slug string) int {
	if s, ok := legacyReviewSteps[slug]; ok {
		slug = s
	}
	for i, s := range reviewSteps {
		if s.Slug == slug {
			return i
		}
	}
	return 0
}

// ReviewStepTab はステッパーに並べるステップのタブです
type ReviewStepTab struct {
	Slug       string
	Label      string
	Badge      string
	BadgeAlert bool
	Active     bool
	Passed     bool // 表示中のステップより前のステップ
}

// ReviewPhase はステッパーのフェーズ（Get Clear など）の見出しと、その中のステップです
type ReviewPhase struct {
	Label  string
	Active bool
	Steps  []ReviewStepTab
}

// ReviewProjectEntry はプロジェクト点検の目次の 1 件です
type ReviewProjectEntry struct {
	model.Project
	Reviewed bool // このレビューで点検済みか
}

// ReviewData は週次レビュー画面の描画データです
type ReviewData struct {
	Step        string
	Title       string
	Description string
	Phases      []ReviewPhase
	Prev        *reviewStepDef
	Next        *reviewStepDef
	Review      model.Review
	Counts      model.SidebarCounts

	// sweep
	Triggers      []model.TriggerCategory
	EditTriggers  bool
	TriggerGroups []string // 追加フォームで選べる既存のカテゴリ
	Captured      []model.Item

	// inbox
	Process *ProcessData

	// calendar
	RecentDone []model.Item
	Overdue    []model.Item
	Upcoming   []model.Item
	LaterCount int

	// next
	ContextSections []model.ContextSection
	NextCount       int
	StaleCount      int

	// waiting
	WaitingPending  []model.Item
	WaitingReviewed []model.Item

	// projects
	Projects         []ReviewProjectEntry
	ProjectDetail    *model.ProjectReviewDetail
	ProjectIndex     int // 表示中のプロジェクトの位置（1 始まり）
	ProjectsReviewed int
	PrevProjectID    int64
	NextProjectID    int64
	CurrentReviewed  bool

	// someday
	SomedayItems    []model.Item
	SomedayProjects []ReviewProjectEntry
	SomedayAll      bool
	SomedayHidden   int

	// summary
	Stats model.ReviewStats
}

// PartURL はステップ内の自動再描画する部分（part=body / toc）の取得 URL を返します
func (d ReviewData) PartURL(part string) string {
	q := url.Values{"part": {part}}
	if d.ProjectDetail != nil {
		q.Set("project", strconv.FormatInt(d.ProjectDetail.Project.ID, 10))
	}
	if d.SomedayAll {
		q.Set("all", "1")
	}
	return "/review/step/" + d.Step + "?" + q.Encode()
}

// CurrentProjectID はプロジェクト点検で表示中のプロジェクトの ID です（なければ 0）
func (d ReviewData) CurrentProjectID() int64 {
	if d.ProjectDetail == nil {
		return 0
	}
	return d.ProjectDetail.Project.ID
}

// ProjectsReviewedPercent は点検済みのプロジェクトの割合（0〜100）です
func (d ReviewData) ProjectsReviewedPercent() int {
	if len(d.Projects) == 0 {
		return 0
	}
	return d.ProjectsReviewed * 100 / len(d.Projects)
}

// pushURL は表示中のステップを表す画面 URL です
func (d ReviewData) pushURL() string {
	u := "/?view=review&step=" + d.Step
	if d.Step == "projects" && d.ProjectDetail != nil {
		u += "&project=" + strconv.FormatInt(d.ProjectDetail.Project.ID, 10)
	}
	if d.SomedayAll {
		u += "&all=1"
	}
	return u
}

// StartReview は週次レビューを最初のステップから開きます
func (h *Handler) StartReview(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/?view=review", http.StatusSeeOther)
}

// ReviewStep は指定ステップのレビュー画面を描画します。
// part=body / toc のときは、そのステップ内で自動再描画する部分だけを返します。
func (h *Handler) ReviewStep(w http.ResponseWriter, r *http.Request) {
	h.renderReviewStep(w, r, r.PathValue("step"))
}

func (h *Handler) renderReviewStep(w http.ResponseWriter, r *http.Request, slug string) {
	data, err := h.buildReviewData(r, slug)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	switch r.URL.Query().Get("part") {
	case "body":
		h.Render(w, "review_step_body", data)
		return
	case "toc":
		h.Render(w, "review_project_toc", data)
		return
	}
	h.PushURL(w, r, data.pushURL())
	h.Render(w, "review_step.html", data)
}

// buildReviewData はステップ（不明な値は先頭）の描画データを組み立てます。表示中のレビューがなければ始めます。
func (h *Handler) buildReviewData(r *http.Request, slug string) (ReviewData, error) {
	review, err := db.GetOrStartReview(h.DB)
	if err != nil {
		return ReviewData{}, err
	}
	idx := findReviewStep(slug)
	step := reviewSteps[idx]
	counts, _ := db.GetSidebarCounts(h.DB)
	q := r.URL.Query()

	data := ReviewData{
		Step:        step.Slug,
		Title:       step.Title,
		Description: step.Description,
		Review:      *review,
		Counts:      counts,
	}
	if idx > 0 {
		data.Prev = &reviewSteps[idx-1]
	}
	if idx < len(reviewSteps)-1 {
		data.Next = &reviewSteps[idx+1]
	}
	data.Phases = buildReviewPhases(idx, counts)

	now := time.Now()
	switch step.Slug {
	case "sweep":
		prompts, err := db.GetTriggerPrompts(h.DB)
		if err != nil {
			return data, err
		}
		data.Triggers = model.GroupTriggerPrompts(prompts)
		for _, c := range data.Triggers {
			data.TriggerGroups = append(data.TriggerGroups, c.Name)
		}
		data.Captured, _ = db.GetCapturedSince(h.DB, review.ID, 50)
	case "inbox":
		process := h.buildProcessData(parseIDList(q.Get("skip")), parseIDList(q.Get("exclude")))
		process.InReview = true
		data.Process = &process
	case "calendar":
		h.fillReviewCalendar(&data, now)
	case "next":
		items, _ := db.GetItems(h.DB, model.ItemFilter{View: "next"})
		contexts, _ := db.GetContexts(h.DB)
		data.ContextSections = groupItemsByContext(items, contexts)
		data.NextCount = len(items)
		for _, it := range items {
			if it.IsStaleAction() {
				data.StaleCount++
			}
		}
	case "waiting":
		items, _ := db.GetItems(h.DB, model.ItemFilter{View: "waiting"})
		for _, it := range items {
			if review.Covers(it.LastReviewedAt) {
				data.WaitingReviewed = append(data.WaitingReviewed, it)
			} else {
				data.WaitingPending = append(data.WaitingPending, it)
			}
		}
	case "projects":
		if err := h.fillReviewProjects(&data, q.Get("project"), now); err != nil {
			return data, err
		}
	case "someday":
		data.SomedayAll = q.Get("all") == "1"
		data.SomedayItems, _ = db.GetSomedayItemsForReview(h.DB, data.SomedayAll)
		projects, _ := db.GetProjects(h.DB, "someday")
		cutoff := now.AddDate(0, 0, -7)
		for _, p := range projects {
			stale := p.LastReviewedAt == nil || !p.LastReviewedAt.After(cutoff)
			if data.SomedayAll || stale {
				data.SomedayProjects = append(data.SomedayProjects, ReviewProjectEntry{Project: p, Reviewed: review.Covers(p.LastReviewedAt)})
			}
		}
		if !data.SomedayAll {
			data.SomedayHidden = counts.Someday + counts.SomedayProjects - len(data.SomedayItems) - len(data.SomedayProjects)
		}
	case "summary":
		data.Stats, err = db.GetReviewStats(h.DB, review)
		if err != nil {
			return data, err
		}
	}
	return data, nil
}

// buildReviewPhases はステッパーの表示（フェーズごとのタブと件数バッジ）を組み立てます
func buildReviewPhases(active int, counts model.SidebarCounts) []ReviewPhase {
	var phases []ReviewPhase
	for i, s := range reviewSteps {
		tab := ReviewStepTab{Slug: s.Slug, Label: s.Label, Active: i == active, Passed: i < active}
		switch s.Slug {
		case "inbox":
			if counts.Inbox > 0 {
				tab.Badge, tab.BadgeAlert = strconv.Itoa(counts.Inbox), true
			}
		case "calendar":
			if counts.ScheduledOverdueToday > 0 {
				tab.Badge, tab.BadgeAlert = strconv.Itoa(counts.ScheduledOverdueToday), true
			}
		case "waiting":
			if counts.Waiting > 0 {
				tab.Badge = strconv.Itoa(counts.Waiting)
			}
		case "projects":
			if counts.StalledProjects > 0 {
				tab.Badge, tab.BadgeAlert = "停滞 "+strconv.Itoa(counts.StalledProjects), true
			}
		}
		if n := len(phases); n > 0 && phases[n-1].Label == s.Phase {
			phases[n-1].Steps = append(phases[n-1].Steps, tab)
			phases[n-1].Active = phases[n-1].Active || tab.Active
			continue
		}
		phases = append(phases, ReviewPhase{Label: s.Phase, Active: tab.Active, Steps: []ReviewStepTab{tab}})
	}
	return phases
}

// reviewCalendarDays は「予定」ステップで今後の予定として見せる日数です
const reviewCalendarDays = 14

// fillReviewCalendar は「予定」ステップ用に、最近の完了・期限切れ・今後の予定を集めます
func (h *Handler) fillReviewCalendar(data *ReviewData, now time.Time) {
	done, _ := db.GetItems(h.DB, model.ItemFilter{View: "done", Limit: 200})
	weekAgo := now.AddDate(0, 0, -7)
	for _, it := range done {
		if it.CompletedAt != nil && it.CompletedAt.After(weekAgo) {
			data.RecentDone = append(data.RecentDone, it)
		}
	}

	today := now.In(time.Local).Format("2006-01-02")
	horizon := now.In(time.Local).AddDate(0, 0, reviewCalendarDays).Format("2006-01-02")
	scheduled, _ := db.GetItems(h.DB, model.ItemFilter{View: "scheduled"})
	for _, it := range scheduled {
		due, start := it.FormattedDueDate(), it.FormattedStartDate()
		switch {
		case due != "" && due < today:
			data.Overdue = append(data.Overdue, it)
		case (due != "" && due <= horizon) || (start != "" && start > today && start <= horizon):
			data.Upcoming = append(data.Upcoming, it)
		default:
			data.LaterCount++
		}
	}
}

// fillReviewProjects はプロジェクト点検用に、目次と表示する 1 件を組み立てます。
// 表示するのは指定のプロジェクト、なければ点検順で最初の未点検のものです（すべて点検済みなら nil）。
func (h *Handler) fillReviewProjects(data *ReviewData, projectParam string, now time.Time) error {
	queue, err := db.GetReviewProjectQueue(h.DB)
	if err != nil {
		return err
	}
	requested, _ := strconv.ParseInt(projectParam, 10, 64)
	current := -1
	for i, p := range queue {
		entry := ReviewProjectEntry{Project: p, Reviewed: data.Review.Covers(p.LastReviewedAt)}
		data.Projects = append(data.Projects, entry)
		if entry.Reviewed {
			data.ProjectsReviewed++
		}
		if p.ID == requested {
			current = i
		}
	}
	if current < 0 {
		for i, e := range data.Projects {
			if !e.Reviewed {
				current = i
				break
			}
		}
	}
	if current < 0 {
		return nil
	}

	detail, err := db.GetProjectReviewDetail(h.DB, data.Projects[current].ID, now)
	if err != nil {
		return err
	}
	data.ProjectDetail = detail
	data.ProjectIndex = current + 1
	data.CurrentReviewed = data.Projects[current].Reviewed
	if current > 0 {
		data.PrevProjectID = data.Projects[current-1].ID
	}
	if current < len(data.Projects)-1 {
		data.NextProjectID = data.Projects[current+1].ID
	}
	return nil
}

// CompleteReview はレビューの完了を記録し、サマリーを描画します
func (h *Handler) CompleteReview(w http.ResponseWriter, r *http.Request) {
	review, err := db.GetOrStartReview(h.DB)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := db.CompleteReview(h.DB, review.ID); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.Trigger(w, "projectChanged")
	h.renderReviewStep(w, r, "summary")
}

// RestartReview は新しいレビューを始め、最初のステップを描画します（完了したレビューの直後にもう一度行う場合）
func (h *Handler) RestartReview(w http.ResponseWriter, r *http.Request) {
	if _, err := db.StartReview(h.DB); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.Trigger(w, "projectChanged")
	h.renderReviewStep(w, r, "sweep")
}

// MarkProjectReviewed はプロジェクトの点検完了を記録します。
// stay=1 なら記録だけ行い（Someday のプロジェクトの「引き続き保留」）、
// そうでなければ次の未点検のプロジェクトのプロジェクト点検画面を返します。
func (h *Handler) MarkProjectReviewed(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid project ID", http.StatusBadRequest)
		return
	}
	if err := db.MarkProjectReviewed(h.DB, id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.Trigger(w, "projectChanged")
	if r.URL.Query().Get("stay") == "1" {
		w.WriteHeader(http.StatusOK)
		return
	}
	r.URL.RawQuery = "" // 次の未点検のプロジェクトを選ばせる
	h.renderReviewStep(w, r, "projects")
}

// AddProjectItemInReview はプロジェクト点検で Next Action を追加します。
// Smart Add の #コンテキスト・~開始日・^期日を解釈し、プロジェクトは点検中のものに固定します。
func (h *Handler) AddProjectItemInReview(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid project ID", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	raw := strings.TrimSpace(r.FormValue("title"))
	if raw == "" {
		http.Error(w, "Title is required", http.StatusBadRequest)
		return
	}
	proj, err := db.GetProjectByID(h.DB, id)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "Project not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// @相手・+プロジェクトは解釈しない（点検中のプロジェクトの Next Action として登録する）
	parsed := smartadd.ParseWith(raw, time.Now(), smartadd.Options{})
	title := parsed.CleanTitle
	if title == "" {
		title = raw
	}
	item := &model.Item{
		Title:      title,
		Status:     "next",
		ProjectID:  &id,
		StartDate:  parsed.StartDate,
		DueDate:    parsed.DueDate,
		Recurrence: "none",
	}
	for _, name := range parsed.Contexts {
		if c, err := db.FindOrCreateContext(h.DB, name); err == nil && c != nil {
			item.Contexts = append(item.Contexts, *c)
		}
	}
	newID, err := db.CreateItem(h.DB, item)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	item.ProjectName = proj.Name
	h.TriggerJSON(w, map[string]any{
		"itemChanged":    true,
		"contextChanged": true,
		"projectChanged": true,
		"itemCaptured": map[string]any{
			"id":      newID,
			"message": url.QueryEscape(captureToastMessage(item)),
		},
	})
	w.WriteHeader(http.StatusOK)
}

// MarkItemReviewed は Waiting / Someday のアイテムの点検完了（引き続き待つ・保留）を記録します
func (h *Handler) MarkItemReviewed(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid item ID", http.StatusBadRequest)
		return
	}
	if err := db.MarkItemReviewed(h.DB, id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.Trigger(w, "itemChanged")
	w.WriteHeader(http.StatusOK)
}

// followUpTitle は Waiting For の催促として作る Next Action のタイトルです
func followUpTitle(it *model.Item) string {
	if it.WaitingOn != "" {
		return it.WaitingOn + "に「" + it.Title + "」を確認する"
	}
	return "「" + it.Title + "」の状況を確認する"
}

// FollowUpWaiting は Waiting For の催促を Next Action として作ります（同じプロジェクト・コンテキスト）。
// 待っているアイテムはそのまま残し、点検済みにします。
func (h *Handler) FollowUpWaiting(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid item ID", http.StatusBadRequest)
		return
	}
	it, err := db.GetItemByID(h.DB, id)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "Item not found", http.StatusNotFound)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	action := &model.Item{
		Title:      followUpTitle(it),
		Status:     "next",
		ProjectID:  it.ProjectID,
		Recurrence: "none",
		Contexts:   it.Contexts,
	}
	newID, err := db.CreateItem(h.DB, action)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := db.MarkItemReviewed(h.DB, id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	action.ProjectName = it.ProjectName
	h.TriggerJSON(w, map[string]any{
		"itemChanged": true,
		"itemCaptured": map[string]any{
			"id":      newID,
			"message": url.QueryEscape(captureToastMessage(action)),
		},
	})
	w.WriteHeader(http.StatusOK)
}

// トリガーリストの表示と編集（洗い出しステップ内の #review-triggers を差し替える）

// ReviewTriggers はトリガーリストを返します（edit=1 なら編集フォーム）
func (h *Handler) ReviewTriggers(w http.ResponseWriter, r *http.Request) {
	h.renderTriggers(w, r.URL.Query().Get("edit") == "1")
}

func (h *Handler) renderTriggers(w http.ResponseWriter, edit bool) {
	prompts, err := db.GetTriggerPrompts(h.DB)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	data := ReviewData{Step: "sweep", EditTriggers: edit, Triggers: model.GroupTriggerPrompts(prompts)}
	if review, err := db.GetCurrentReview(h.DB, time.Now()); err == nil && review != nil {
		data.Review = *review
	}
	for _, c := range data.Triggers {
		data.TriggerGroups = append(data.TriggerGroups, c.Name)
	}
	h.Render(w, "review_triggers", data)
}

// CreateTriggerPrompt はトリガーを追加し、編集フォームを返します
func (h *Handler) CreateTriggerPrompt(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if _, err := db.CreateTriggerPrompt(h.DB, r.FormValue("category"), r.FormValue("text")); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	h.renderTriggers(w, true)
}

// UpdateTriggerPrompt はトリガーの文言を変更します（入力欄の change で送られる）
func (h *Handler) UpdateTriggerPrompt(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid trigger ID", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := db.UpdateTriggerPrompt(h.DB, id, r.FormValue("text")); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusOK)
}

// DeleteTriggerPrompt はトリガーを削除し、編集フォームを返します
func (h *Handler) DeleteTriggerPrompt(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid trigger ID", http.StatusBadRequest)
		return
	}
	if err := db.DeleteTriggerPrompt(h.DB, id); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.renderTriggers(w, true)
}

// MoveTriggerPrompt はトリガーをカテゴリ内で上下に動かし、編集フォームを返します（dir=up / down）
func (h *Handler) MoveTriggerPrompt(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "Invalid trigger ID", http.StatusBadRequest)
		return
	}
	if err := db.MoveTriggerPrompt(h.DB, id, r.URL.Query().Get("dir")); err != nil && !errors.Is(err, sql.ErrNoRows) {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.renderTriggers(w, true)
}
