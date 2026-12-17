package handler

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"gtd/internal/db"
	"gtd/internal/model"
)

func postForm(t *testing.T, mux http.Handler, method, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s %s: expected 200, got %d: %s", method, path, rec.Code, rec.Body.String())
	}
	return rec
}

func TestQuickCaptureWaitingOn(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()

	rec := postForm(t, mux, "POST", "/items", url.Values{"title": {"見積もりの回答 ＠経理部"}})
	if trig := rec.Header().Get("HX-Trigger"); !strings.Contains(trig, url.QueryEscape("相手 経理部")) {
		t.Errorf("toast should mention the waiting-on person: %s", trig)
	}

	items, _ := db.GetItems(h.DB, model.ItemFilter{View: "waiting"})
	if len(items) != 1 || items[0].Title != "見積もりの回答" || items[0].WaitingOn != "経理部" || items[0].WaitingSince == nil {
		t.Fatalf("waiting item not created as expected: %+v", items)
	}

	body := getBody(t, mux, "/partials/items?view=waiting")
	if !strings.Contains(body, "tag-waiting") || !strings.Contains(body, "経理部・今日から") {
		t.Errorf("waiting card should show person and days")
	}

	// 詳細ペインに相手欄が出て、保存で書き換えられる
	id := items[0].ID
	detail := getBody(t, mux, fmt.Sprintf("/items/%d/detail", id))
	if !strings.Contains(detail, `name="waiting_on"`) || !strings.Contains(detail, `value="経理部"`) {
		t.Errorf("detail pane should have the waiting_on field")
	}
	postForm(t, mux, "PUT", fmt.Sprintf("/items/%d", id), url.Values{
		"title": {"見積もりの回答"}, "status": {"waiting"}, "waiting_on": {"部長"},
	})
	it, _ := db.GetItemByID(h.DB, id)
	if it.WaitingOn != "部長" {
		t.Fatalf("WaitingOn = %q, want 部長", it.WaitingOn)
	}

	// Next の詳細には相手欄を出さず、相手欄のない保存では相手を消さない
	nextID, _ := db.CreateItem(h.DB, &model.Item{Title: "資料作成", Status: "next"})
	if strings.Contains(getBody(t, mux, fmt.Sprintf("/items/%d/detail", nextID)), `name="waiting_on"`) {
		t.Errorf("non-waiting detail should not show the waiting_on field")
	}
	postForm(t, mux, "PUT", fmt.Sprintf("/items/%d", id), url.Values{"title": {"見積もりの回答"}, "status": {"waiting"}})
	if it, _ := db.GetItemByID(h.DB, id); it.WaitingOn != "部長" {
		t.Fatalf("WaitingOn cleared by a form without the field: %q", it.WaitingOn)
	}
}

func TestConvertItemToProjectHandler(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()

	id, _ := db.CreateItem(h.DB, &model.Item{Title: "展示会の準備", Status: "inbox"})

	detail := getBody(t, mux, fmt.Sprintf("/items/%d/detail", id))
	if !strings.Contains(detail, fmt.Sprintf(`hx-post="/items/%d/to-project"`, id)) {
		t.Fatalf("detail pane should offer promote-to-project")
	}

	rec := postForm(t, mux, "POST", fmt.Sprintf("/items/%d/to-project", id), url.Values{"first_action": {"ブースの申込"}})
	trig := rec.Header().Get("HX-Trigger")
	if !strings.Contains(trig, "itemPromoted") || !strings.Contains(trig, "projectChanged") {
		t.Fatalf("HX-Trigger = %s", trig)
	}
	projects, _ := db.GetProjects(h.DB, "active")
	if len(projects) != 1 || projects[0].Name != "展示会の準備" {
		t.Fatalf("projects = %+v", projects)
	}

	// 存在しないアイテムは 404
	req := httptest.NewRequest("POST", "/items/9999/to-project", nil)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("missing item: got %d, want 404", rr.Code)
	}
}

func TestProcessView(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()

	// Inbox が空なら Inbox Zero
	body := getBody(t, mux, "/views/process")
	if !strings.Contains(body, `id="process-container"`) || !strings.Contains(body, "Inbox Zero") {
		t.Fatalf("empty inbox should show Inbox Zero")
	}

	first, _ := db.CreateItem(h.DB, &model.Item{Title: "一件目", Status: "inbox"})
	second, _ := db.CreateItem(h.DB, &model.Item{Title: "二件目", Status: "inbox"})
	_, _ = db.CreateItem(h.DB, &model.Item{Title: "Next のもの", Status: "next"})
	_, _ = db.CreateProject(h.DB, &model.Project{Name: "既存PJ"})

	// 作成順の先頭 1 件を出し、URL を /?view=process にする
	req := httptest.NewRequest("GET", "/views/process", nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", mainPaneTarget)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	body = rec.Body.String()
	if !strings.Contains(body, fmt.Sprintf(`data-item-id="%d"`, first)) || !strings.Contains(body, "一件目") {
		t.Fatalf("process view should show the oldest inbox item")
	}
	if strings.Contains(body, "二件目") || strings.Contains(body, "Next のもの") {
		t.Errorf("process view should show only one inbox item")
	}
	if !strings.Contains(body, "残り <strong>2</strong> 件") || !strings.Contains(body, "既存PJ") {
		t.Errorf("process view should show remaining count and project choices")
	}
	if got := rec.Header().Get("HX-Push-Url"); got != "/?view=process" {
		t.Errorf("HX-Push-Url = %q", got)
	}

	// 飛ばした 1 件は除く
	body = getBody(t, mux, fmt.Sprintf("/views/process?skip=%d", first))
	if !strings.Contains(body, fmt.Sprintf(`data-item-id="%d"`, second)) || !strings.Contains(body, fmt.Sprintf(`data-skip="%d"`, first)) {
		t.Fatalf("skipped item should be excluded and carried over")
	}

	// 飛ばしたものしか残っていなければ先頭に戻る
	body = getBody(t, mux, fmt.Sprintf("/views/process?skip=%d,%d,abc", first, second))
	if !strings.Contains(body, fmt.Sprintf(`data-item-id="%d"`, first)) || !strings.Contains(body, "もう一度") {
		t.Fatalf("should wrap around when only skipped items remain")
	}

	// 削除の取り消し待ちは、飛ばしたものしか残っていなくても出さない
	body = getBody(t, mux, fmt.Sprintf("/views/process?skip=%d&exclude=%d", first, second))
	if !strings.Contains(body, fmt.Sprintf(`data-item-id="%d"`, first)) || !strings.Contains(body, "残り <strong>1</strong> 件") {
		t.Fatalf("excluded item should not be shown or counted")
	}
	body = getBody(t, mux, fmt.Sprintf("/views/process?exclude=%d,%d", first, second))
	if !strings.Contains(body, "Inbox Zero") {
		t.Fatalf("all excluded should be Inbox Zero")
	}

	// 既存プロジェクトへ Next として追加し、Waiting は相手つきで振り分けられる
	pid := mustProjectID(t, h)
	postForm(t, mux, "PATCH", fmt.Sprintf("/items/%d/status", first), url.Values{"status": {"next"}, "project_id": {fmt.Sprint(pid)}})
	it, _ := db.GetItemByID(h.DB, first)
	if it.Status != "next" || it.ProjectID == nil || *it.ProjectID != pid {
		t.Fatalf("assign to project failed: %+v", it)
	}
	postForm(t, mux, "PATCH", fmt.Sprintf("/items/%d/status", second), url.Values{"status": {"waiting"}, "waiting_on": {"山田さん"}})
	it, _ = db.GetItemByID(h.DB, second)
	if it.Status != "waiting" || it.WaitingOn != "山田さん" {
		t.Fatalf("waiting with person failed: %+v", it)
	}

	// 振り分けが終われば Inbox Zero。ページとして直接開いても描画できる
	if !strings.Contains(getBody(t, mux, "/views/process"), "Inbox Zero") {
		t.Errorf("should reach Inbox Zero after processing")
	}
	page := getBody(t, mux, "/?view=process")
	if !strings.Contains(page, `id="process-container"`) || !strings.Contains(page, "<html") {
		t.Errorf("/?view=process should render the full page with the process view")
	}
}

func mustProjectID(t *testing.T, h *Handler) int64 {
	t.Helper()
	projects, err := db.GetProjects(h.DB, "active")
	if err != nil || len(projects) == 0 {
		t.Fatalf("no active project: %v", err)
	}
	return projects[0].ID
}

func TestGroupItemsByContext(t *testing.T) {
	pc := model.Context{ID: 1, Name: "#PC"}
	call := model.Context{ID: 2, Name: "#電話"}
	items := []model.Item{
		{ID: 10, Contexts: []model.Context{call}},
		{ID: 11},
		{ID: 12, Contexts: []model.Context{pc, call}}, // 複数なら最初のコンテキストだけに入れる
		{ID: 13, Contexts: []model.Context{call}},
	}
	got := groupItemsByContext(items, []model.Context{pc, call, {ID: 3, Name: "#空"}})

	var summary []string
	for _, sec := range got {
		ids := make([]string, len(sec.Items))
		for i, it := range sec.Items {
			ids[i] = fmt.Sprint(it.ID)
		}
		summary = append(summary, sec.Key+":"+strings.Join(ids, ","))
	}
	want := "ctx-1:12 ctx-2:10,13 none:11"
	if strings.Join(summary, " ") != want {
		t.Fatalf("groups = %v, want %s", summary, want)
	}
}

func TestNextViewGroupsByContextOnlyForAll(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()

	pc, _ := db.FindOrCreateContext(h.DB, "#PC")
	_, _ = db.CreateItem(h.DB, &model.Item{Title: "報告書", Status: "next", Contexts: []model.Context{*pc}})
	_, _ = db.CreateItem(h.DB, &model.Item{Title: "散歩", Status: "next"})

	body := getBody(t, mux, "/partials/items?view=next")
	if !strings.Contains(body, fmt.Sprintf(`data-group-key="ctx-%d"`, pc.ID)) || !strings.Contains(body, `data-group-key="none"`) {
		t.Fatalf("「すべて」はコンテキスト別にまとめる")
	}
	if strings.Index(body, "報告書") > strings.Index(body, "散歩") {
		t.Errorf("コンテキストなしは最後にまとめる")
	}

	// コンテキストで絞り込んだときはまとめない
	body = getBody(t, mux, fmt.Sprintf("/partials/items?view=next&context_id=%d", pc.ID))
	if strings.Contains(body, "data-group-key") || !strings.Contains(body, "報告書") {
		t.Errorf("絞り込み時は通常の一覧にする")
	}
}

func TestQuickCaptureProjectRef(t *testing.T) {
	h, mux, cleanup := setupTestServer(t)
	defer cleanup()

	pid, _ := db.CreateProject(h.DB, &model.Project{Name: "社内勉強会"})
	_, _ = db.CreateProject(h.DB, &model.Project{Name: "展示会A"})
	_, _ = db.CreateProject(h.DB, &model.Project{Name: "展示会B"})
	_, _ = db.CreateProject(h.DB, &model.Project{Name: "完了済みPJ", Status: "done"})

	// 前方一致 1 件 → そのプロジェクトの Next として登録し、通知に「開く」用の ID を含める
	rec := postForm(t, mux, "POST", "/items", url.Values{"title": {"会議室を押さえる +社内"}})
	trig := rec.Header().Get("HX-Trigger")
	if !strings.Contains(trig, "itemCaptured") || !strings.Contains(trig, url.QueryEscape("プロジェクト 社内勉強会")) {
		t.Errorf("HX-Trigger = %s", trig)
	}
	items, _ := db.GetItems(h.DB, model.ItemFilter{View: "project", ProjectID: &pid})
	if len(items) != 1 || items[0].Title != "会議室を押さえる" || items[0].Status != "next" {
		t.Fatalf("project item = %+v", items)
	}

	// 複数一致・一致なし（完了済みは対象外）→ Inbox に登録し、トークンはタイトルに残す
	for _, c := range []struct{ input, title, note string }{
		{"ブース設営 +展示会", "ブース設営 +展示会", "複数あります"},
		{"振り返り +完了済み", "振り返り +完了済み", "見つかりません"},
	} {
		rec := postForm(t, mux, "POST", "/items", url.Values{"title": {c.input}})
		if trig := rec.Header().Get("HX-Trigger"); !strings.Contains(trig, url.QueryEscape(c.note)) {
			t.Errorf("%s: notice should mention %q: %s", c.input, c.note, trig)
		}
	}
	inbox, _ := db.GetInboxItems(h.DB)
	if len(inbox) != 2 || inbox[0].Title != "ブース設営 +展示会" || inbox[1].Title != "振り返り +完了済み" {
		t.Fatalf("inbox = %+v", inbox)
	}

	// 詳細ペインのタイトル編集では @ / + を解釈しない（打ちかけの値で決まらないように）
	id := inbox[0].ID
	postForm(t, mux, "PUT", fmt.Sprintf("/items/%d", id), url.Values{"title": {"ブース設営 @山 +社"}, "status": {"inbox"}})
	it, _ := db.GetItemByID(h.DB, id)
	if it.Title != "ブース設営 @山 +社" || it.WaitingOn != "" || it.ProjectID != nil || it.Status != "inbox" {
		t.Fatalf("detail edit should keep @/+ as text: %+v", it)
	}
}
