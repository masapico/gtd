package model

import "time"

// Review は週次レビュー 1 回分の実施記録です
type Review struct {
	ID           int64
	StartedAt    time.Time
	CompletedAt  *time.Time
	InboxAtStart int // 開始時点の Inbox 件数
}

// IsCompleted はレビューを完了として記録済みかを返します
func (r Review) IsCompleted() bool {
	return r.CompletedAt != nil
}

// Covers は時刻 t（点検日時など）がこのレビューの開始以降かを返します
func (r Review) Covers(t *time.Time) bool {
	return t != nil && !t.Before(r.StartedAt)
}

// TriggerPrompt は「頭の中を空にする」ためのトリガーリストの 1 項目です
type TriggerPrompt struct {
	ID        int64
	Category  string
	Text      string
	SortOrder int
}

// TriggerCategory は同じカテゴリのトリガーをまとめたものです
type TriggerCategory struct {
	Name    string
	Prompts []TriggerPrompt
}

// GroupTriggerPrompts はトリガーを登場順のカテゴリごとにまとめます
func GroupTriggerPrompts(prompts []TriggerPrompt) []TriggerCategory {
	var cats []TriggerCategory
	for _, p := range prompts {
		if n := len(cats); n > 0 && cats[n-1].Name == p.Category {
			cats[n-1].Prompts = append(cats[n-1].Prompts, p)
			continue
		}
		cats = append(cats, TriggerCategory{Name: p.Category, Prompts: []TriggerPrompt{p}})
	}
	return cats
}

// ReviewStats はレビュー完了サマリーの集計です
type ReviewStats struct {
	Since            time.Time // 完了数を数え始めた日時（前回のレビューの完了、なければ 7 日前）
	HasPrevious      bool      // 前回のレビューの記録があるか
	Completed        int       // Since 以降に完了したアイテム数
	InboxAtStart     int       // レビュー開始時の Inbox 件数
	InboxRemaining   int       // 今の Inbox 件数
	ItemsAdded       int       // レビュー中に追加したアイテム数
	ActionsAdded     int       // そのうち Next Action（追加後に完了したものを含む）
	ProjectsTotal    int       // 進行中のプロジェクト数
	ProjectsReviewed int       // そのうちレビュー中に点検したもの
	ItemsReviewed    int       // レビュー中に見直した（点検済みにした）Waiting / Someday の件数
}

// ProjectsUnreviewed はまだ点検していない進行中プロジェクトの数です
func (s ReviewStats) ProjectsUnreviewed() int {
	return max(s.ProjectsTotal-s.ProjectsReviewed, 0)
}

// ProjectReviewRecentDays はプロジェクト点検で「最近の完了」として見せる日数です
const ProjectReviewRecentDays = 14

// ProjectReviewRecentLimit はプロジェクト点検で見せる「最近の完了」の最大件数です
const ProjectReviewRecentLimit = 5

// ProjectReviewDetail はプロジェクト点検で表示する、プロジェクトの中身の区分けです
type ProjectReviewDetail struct {
	Project        Project
	Available      []Item // 今すぐ実行できる Next Action
	Blocked        []Item // 順次プロジェクトで前のステップを待っている後続ステップ
	Deferred       []Item // 開始日が来ていない Next Action
	Waiting        []Item
	Someday        []Item
	Inbox          []Item // プロジェクトに入っているが未整理のもの
	ReferenceCount int
	RecentDone     []Item // 最近（ProjectReviewRecentDays 日以内）の完了、新しい順
	RecentDoneMore int    // 表示しきれなかった最近の完了の件数
}

// OpenCount は未完了のアイテム数（資料を除く）です
func (d ProjectReviewDetail) OpenCount() int {
	return len(d.Available) + len(d.Blocked) + len(d.Deferred) + len(d.Waiting) + len(d.Someday) + len(d.Inbox)
}

// StaleActionDays はこの日数を超えて残っている Next Action を、レビューで「古い」と強調します
const StaleActionDays = 30

// AgeDays はアイテムを作成してからの経過日数（ローカルの暦日）です
func (i Item) AgeDays() int {
	return CalculateWaitingDays(&i.CreatedAt, time.Now())
}

// IsStaleAction は長く手つかずの Next Action かを返します
func (i Item) IsStaleAction() bool {
	return i.Status == "next" && i.AgeDays() > StaleActionDays
}

// DaysSince は時刻 t からの経過日数（ローカルの暦日）です。t が nil なら -1 です。
func DaysSince(t *time.Time, now time.Time) int {
	return CalculateWaitingDays(t, now)
}
