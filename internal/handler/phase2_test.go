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
