package handler

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"gtd/internal/db"
	"gtd/internal/model"
)

func getPage(t *testing.T, mux http.Handler, path string, mainPane bool) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("HX-Request", "true")
	if mainPane {
		req.Header.Set("HX-Target", mainPaneTarget)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: expected 200, got %d: %s", path, rec.Code, rec.Body.String())
	}
	return rec
}

func TestReviewStepsRender(t *testing.T) {
	_, mux, cleanup := setupTestServer(t)
	defer cleanup()

	cases := map[string]string{
		"sweep":    "頭の中を空にする",
		"inbox":    "Inbox をゼロにする",
		"calendar": "過去と今後の予定を確認する",
		"next":     "Next Actions を見直す",
		"waiting":  "Waiting For を見直す",
		"projects": "プロジェクトを 1 件ずつ点検する",
		"someday":  "Someday を見直し、アイデアを出す",
		"summary":  "週次レビューの完了",
		"1":        "頭の中を空にする", // 旧 URL
		"3":        "Someday を見直し、アイデアを出す",
		"unknown":  "頭の中を空にする",
	}
	for slug, want := range cases {
		body := getPage(t, mux, "/review/step/"+slug, false).Body.String()
		if !strings.Contains(body, want) {
			t.Errorf("step %s: expected %q", slug, want)
		}
		if !strings.Contains(body, `class="review-stepper"`) {
			t.Errorf("step %s: expected stepper", slug)
		}
	}

	// part=body は自動再描画する部分だけを返す
	body := getPage(t, mux, "/review/step/waiting?part=body", false).Body.String()
	if !strings.Contains(body, `id="review-step-body"`) || strings.Contains(body, "review-stepper") {
		t.Errorf("part=body should render only the body: %s", body)
	}
}

func TestReviewSessionIsReused(t *testing.T) {
	_, mux, cleanup := setupTestServer(t)
	defer cleanup()

	re := regexp.MustCompile(`data-review-id="(\d+)"`)
	first := re.FindStringSubmatch(getPage(t, mux, "/review/step/sweep", false).Body.String())
	second := re.FindStringSubmatch(getPage(t, mux, "/review/step/next", false).Body.String())
	if first == nil || second == nil || first[1] != second[1] {
		t.Fatalf("review session should be reused across steps: %v %v", first, second)
	}
}

func TestReviewProjectsOneAtATime(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()

	stalled, _ := db.CreateProject(h.DB, &model.Project{Name: "止まっている案件", Status: "active", Description: "3月末に本番切替"})
	active, _ := db.CreateProject(h.DB, &model.Project{Name: "動いている案件", Status: "active"})
	waiting, _ := db.CreateProject(h.DB, &model.Project{Name: "待っている案件", Status: "active"})

	future := time.Now().AddDate(0, 0, 10).Format("2006-01-02")
	mustCreate := func(it *model.Item) int64 {
		t.Helper()
		id, err := db.CreateItem(h.DB, it)
		if err != nil {
			t.Fatalf("CreateItem: %v", err)
		}
		return id
	}
	mustCreate(&model.Item{Title: "設計書を書く", Status: "next", ProjectID: &active})
	mustCreate(&model.Item{Title: "来週から着手", Status: "next", ProjectID: &active, StartDate: &future})
	mustCreate(&model.Item{Title: "いつか自動化", Status: "someday", ProjectID: &active})
	doneID := mustCreate(&model.Item{Title: "キックオフ済み", Status: "next", ProjectID: &active})
	if _, err := db.UpdateItemStatus(h.DB, doneID, "done"); err != nil {
		t.Fatal(err)
	}
	mustCreate(&model.Item{Title: "回答待ち", Status: "waiting", ProjectID: &waiting, WaitingOn: "田中"})

	// 指定がなければ、停滞しているプロジェクトから
	body := getPage(t, mux, "/review/step/projects", false).Body.String()
	if !strings.Contains(body, fmt.Sprintf(`data-project-id="%d"`, stalled)) || !strings.Contains(body, "data-project-stalled") {
		t.Fatalf("stalled project should come first: %s", body)
	}
	if !strings.Contains(body, "3月末に本番切替") {
		t.Errorf("outcome (description) should be editable in the review")
	}
	if !strings.Contains(body, "点検済み <strong>0</strong> / 3") {
		t.Errorf("progress should show 0 / 3")
	}

	// 中身が区分けして見える
	body = getPage(t, mux, fmt.Sprintf("/review/step/projects?project=%d", active), false).Body.String()
	for _, want := range []string{"次にやること", "設計書を書く", "開始日待ち", "来週から着手", "いつか", "いつか自動化", "最近の完了", "キックオフ済み"} {
		if !strings.Contains(body, want) {
			t.Errorf("project detail should contain %q", want)
		}
	}

	// 点検完了 → 次の未点検（停滞 → 相手待ちのみ → その他 の順）
	req := httptest.NewRequest("POST", fmt.Sprintf("/review/projects/%d/reviewed", stalled), nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", mainPaneTarget)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("reviewed: %d %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), fmt.Sprintf(`data-project-id="%d"`, waiting)) {
		t.Errorf("next unreviewed (waiting-only) project should be shown")
	}
	if got := rec.Header().Get("HX-Push-Url"); got != fmt.Sprintf("/?view=review&step=projects&project=%d", waiting) {
		t.Errorf("HX-Push-Url = %q", got)
	}
	if !strings.Contains(rec.Body.String(), "点検済み <strong>1</strong> / 3") {
		t.Errorf("progress should show 1 / 3")
	}

	// 残りを点検するとすべて点検済み
	postForm(t, mux, "POST", fmt.Sprintf("/review/projects/%d/reviewed", waiting), nil)
	body = postForm(t, mux, "POST", fmt.Sprintf("/review/projects/%d/reviewed", active), nil).Body.String()
	if !strings.Contains(body, "すべてのプロジェクトを点検しました") {
		t.Errorf("all-reviewed state expected: %s", body)
	}

	// stay=1 は記録だけ
	rec = postForm(t, mux, "POST", fmt.Sprintf("/review/projects/%d/reviewed?stay=1", stalled), nil)
	if rec.Body.Len() != 0 {
		t.Errorf("stay=1 should return an empty body")
	}
}

func TestAddProjectItemInReviewParsesSmartAdd(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()

	pID, _ := db.CreateProject(h.DB, &model.Project{Name: "移行", Status: "active"})
	rec := postForm(t, mux, "POST", fmt.Sprintf("/review/projects/%d/items", pID), url.Values{"title": {"手順書を書く #PC ~2099-01-05 @山田"}})
	if !strings.Contains(rec.Header().Get("HX-Trigger"), "itemChanged") {
		t.Errorf("should trigger itemChanged so the project body refreshes")
	}

	items, _ := db.GetItems(h.DB, model.ItemFilter{View: "project", ProjectID: &pID})
	if len(items) != 1 {
		t.Fatalf("expected 1 item, got %d", len(items))
	}
	it := items[0]
	// @ は相手として解釈せず、タイトルに残す（プロジェクトの Next Action として登録する）
	if it.Status != "next" || it.Title != "手順書を書く @山田" || it.FormattedStartDate() != "2099-01-05" {
		t.Errorf("unexpected item: %+v", it)
	}
	if len(it.Contexts) != 1 || it.Contexts[0].Name != "#PC" {
		t.Errorf("context not parsed: %+v", it.Contexts)
	}
}

func TestFollowUpWaitingCreatesNextAction(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()

	pID, _ := db.CreateProject(h.DB, &model.Project{Name: "見積もり", Status: "active"})
	ctx, _ := db.FindOrCreateContext(h.DB, "電話")
	wID, _ := db.CreateItem(h.DB, &model.Item{Title: "見積もりの回答", Status: "waiting", WaitingOn: "山田さん", ProjectID: &pID, Contexts: []model.Context{*ctx}})

	body := getPage(t, mux, "/review/step/waiting", false).Body.String()
	if !strings.Contains(body, fmt.Sprintf(`hx-post="/review/items/%d/follow-up"`, wID)) {
		t.Fatalf("waiting step should offer a follow-up button")
	}

	postForm(t, mux, "POST", fmt.Sprintf("/review/items/%d/follow-up", wID), nil)

	next, _ := db.GetItems(h.DB, model.ItemFilter{View: "next"})
	if len(next) != 1 || next[0].Title != "山田さんに「見積もりの回答」を確認する" {
		t.Fatalf("follow-up action not created: %+v", next)
	}
	if next[0].ProjectID == nil || *next[0].ProjectID != pID || len(next[0].Contexts) != 1 || next[0].Contexts[0].Name != "#電話" {
		t.Errorf("follow-up should inherit project and contexts: %+v", next[0])
	}
	w, _ := db.GetItemByID(h.DB, wID)
	if w.Status != "waiting" || w.LastReviewedAt == nil {
		t.Errorf("waiting item should stay waiting and be marked reviewed: %+v", w)
	}

	body = getPage(t, mux, "/review/step/waiting", false).Body.String()
	if !strings.Contains(body, "確認済み（1）") {
		t.Errorf("reviewed waiting item should move to the reviewed group")
	}
}

func TestCompleteReviewUpdatesSidebar(t *testing.T) {
	_, mux, cleanup := setupTestServer(t)
	defer cleanup()

	sidebar := getPage(t, mux, "/partials/sidebar", false).Body.String()
	if !strings.Contains(sidebar, "未実施") {
		t.Errorf("sidebar should say the review has never been done")
	}

	getPage(t, mux, "/review/step/sweep", false) // レビュー開始
	sidebar = getPage(t, mux, "/partials/sidebar", false).Body.String()
	if !strings.Contains(sidebar, "レビュー中") {
		t.Errorf("sidebar should show the review in progress")
	}

	body := postForm(t, mux, "POST", "/review/complete", nil).Body.String()
	if !strings.Contains(body, "週次レビューを完了しました") || !strings.Contains(body, "新しいレビューを始める") {
		t.Errorf("summary should show the completed state: %s", body)
	}
	sidebar = getPage(t, mux, "/partials/sidebar", false).Body.String()
	if !strings.Contains(sidebar, "前回: 今日") {
		t.Errorf("sidebar should show the last review date")
	}

	// 完了直後に開き直しても新しいレビューは始まらない
	if body := getPage(t, mux, "/review/step/summary", false).Body.String(); !strings.Contains(body, "週次レビューを完了しました") {
		t.Errorf("completed review should still be shown right after completion")
	}

	// 明示的に始め直せる
	body = postForm(t, mux, "POST", "/review/restart", nil).Body.String()
	if !strings.Contains(body, "頭の中を空にする") {
		t.Errorf("restart should open the first step")
	}
	sidebar = getPage(t, mux, "/partials/sidebar", false).Body.String()
	if !strings.Contains(sidebar, "レビュー中") {
		t.Errorf("sidebar should show the new review in progress")
	}
}

func TestReviewTriggerEditing(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()

	body := getPage(t, mux, "/review/step/sweep", false).Body.String()
	if !strings.Contains(body, "誰かに約束したこと") || !strings.Contains(body, `class="review-trigger-check"`) {
		t.Fatalf("default triggers should be listed")
	}

	body = postForm(t, mux, "POST", "/review/triggers", url.Values{"category": {"仕事"}, "text": {"出張の準備は？"}}).Body.String()
	if !strings.Contains(body, "出張の準備は？") || !strings.Contains(body, "編集を終える") {
		t.Fatalf("added trigger should appear in the editor")
	}

	prompts, _ := db.GetTriggerPrompts(h.DB)
	var added model.TriggerPrompt
	for _, p := range prompts {
		if p.Text == "出張の準備は？" {
			added = p
		}
	}
	if added.ID == 0 {
		t.Fatalf("trigger not saved")
	}

	postForm(t, mux, "PUT", fmt.Sprintf("/review/triggers/%d", added.ID), url.Values{"text": {"出張・外出の準備は？"}})
	postForm(t, mux, "POST", fmt.Sprintf("/review/triggers/%d/move?dir=up", added.ID), nil)
	body = postForm(t, mux, "DELETE", fmt.Sprintf("/review/triggers/%d", added.ID), nil).Body.String()
	if strings.Contains(body, "出張・外出") {
		t.Errorf("deleted trigger should disappear")
	}

	req := httptest.NewRequest("POST", "/review/triggers", strings.NewReader(url.Values{"text": {"  "}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("empty trigger should be rejected, got %d", rec.Code)
	}
}

func TestReviewInboxStepUsesProcessMode(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()

	db.CreateItem(h.DB, &model.Item{Title: "未整理のメモ", Status: "inbox"})

	body := getPage(t, mux, "/review/step/inbox", false).Body.String()
	if !strings.Contains(body, `id="process-container"`) || !strings.Contains(body, `data-review="1"`) || !strings.Contains(body, "未整理のメモ") {
		t.Fatalf("inbox step should embed the process mode: %s", body)
	}

	// 処理モードの取り直し（review=1）はレビュー画面ごと返し、URL もレビューのまま
	rec := getPage(t, mux, "/views/process?review=1", true)
	if !strings.Contains(rec.Body.String(), "review-stepper") {
		t.Errorf("process view with review=1 should render inside the review")
	}
	if got := rec.Header().Get("HX-Push-Url"); got != "/?view=review&step=inbox" {
		t.Errorf("HX-Push-Url = %q", got)
	}
}

func TestReviewNextStepFlagsStaleActions(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()

	id, _ := db.CreateItem(h.DB, &model.Item{Title: "ずっと残っている行動", Status: "next"})
	db.CreateItem(h.DB, &model.Item{Title: "新しい行動", Status: "next"})
	if _, err := h.DB.Exec(`UPDATE items SET created_at = datetime('now', '-45 days') WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}

	body := getPage(t, mux, "/review/step/next", false).Body.String()
	if !strings.Contains(body, "45日前から") {
		t.Errorf("stale next action should be flagged")
	}
	if strings.Count(body, "日前から</span>") != 1 {
		t.Errorf("only the stale action should be flagged")
	}
}

func TestReviewSomedayIncludesProjects(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()

	pID, _ := db.CreateProject(h.DB, &model.Project{Name: "いつか行く旅行", Status: "someday"})
	iID, _ := db.CreateItem(h.DB, &model.Item{Title: "楽器を習う", Status: "someday"})

	body := getPage(t, mux, "/review/step/someday", false).Body.String()
	if !strings.Contains(body, "いつか行く旅行") || !strings.Contains(body, "楽器を習う") {
		t.Fatalf("someday step should list projects and items")
	}

	postForm(t, mux, "POST", fmt.Sprintf("/review/items/%d/reviewed", iID), nil)
	postForm(t, mux, "POST", fmt.Sprintf("/review/projects/%d/reviewed?stay=1", pID), nil)
	body = getPage(t, mux, "/review/step/someday", false).Body.String()
	if strings.Contains(body, "楽器を習う") || strings.Contains(body, "いつか行く旅行") {
		t.Errorf("reviewed someday entries should be hidden by default")
	}
	body = getPage(t, mux, "/review/step/someday?all=1", false).Body.String()
	if !strings.Contains(body, "楽器を習う") || !strings.Contains(body, "いつか行く旅行") {
		t.Errorf("all=1 should show everything")
	}
}
