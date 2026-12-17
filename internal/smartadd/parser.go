package smartadd

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// ParsedTask はスマート記法（Smart Add）によって解析されたタスク情報です
type ParsedTask struct {
	RawTitle   string
	CleanTitle string
	Contexts   []string // 例: ["#PC", "#会議"]
	StartDate  *string  // YYYY-MM-DD (開始日 ~)
	DueDate    *string  // YYYY-MM-DD (期日 ^)
	WaitingOn  string   // 待っている相手 (@名前)。指定があれば Waiting For として登録する
	ProjectRef string   // 追加先プロジェクト名の前方一致 (+名前)。照合と、一致しないときにタイトルへ戻すのは呼び出し側が行う
	ProjectTok string   // ProjectRef の元のトークン（+ 付き。一致しなかったときにタイトルへ戻す用）
}

var (
	// 全角記号の正規化用
	fullWidthReplacer = strings.NewReplacer(
		"＃", "#",
		"＾", "^",
		"＠", "@",
		"＋", "+",
		"〜", "~",
		"～", "~", // 波ダッシュ
		"　", " ", // 全角スペースを半角スペースへ
	)

	// 日付フォーマットパターン
	isoDateRegex   = regexp.MustCompile(`^(\d{4})[-/](\d{1,2})[-/](\d{1,2})$`)
	shortDateRegex = regexp.MustCompile(`^(\d{1,2})[-/](\d{1,2})$`)
	plusDaysRegex  = regexp.MustCompile(`^\+(\d+)([dw])$`)
	// 「+1」「+3d」のような数値はプロジェクト指定とみなさない
	numericPlusRegex = regexp.MustCompile(`^\+[\d.,]+[a-z]?$`)
)

// Parse は入力文字列から期日（^）、開始日（~）、コンテキスト（#）、待っている相手（@）、プロジェクト（+）を抽出し、クリーンなタイトルと属性を返します
func Parse(input string, now time.Time) ParsedTask {
	return ParseWith(input, now, Options{People: true, Projects: true})
}

// Options は Parse で解釈する記法を選びます（^期日・~開始日・#コンテキストは常に解釈する）
type Options struct {
	People   bool // @相手 を解釈する
	Projects bool // +プロジェクト を解釈する
}

// ParseWith は opts で選んだ記法だけを解釈します。解釈しない記法のトークンはタイトルに残ります。
// 詳細ペインのタイトル編集のように入力途中で自動保存される場面では、@ / + を無効にして
// 「@山」のような打ちかけの値で相手やプロジェクトが決まってしまうのを防ぎます。
func ParseWith(input string, now time.Time, opts Options) ParsedTask {
	normalized := fullWidthReplacer.Replace(input)
	tokens := strings.Fields(normalized)

	var titleTokens []string
	var contexts []string
	var startDate *string
	var dueDate *string
	var waitingOn string
	var projectRef, projectTok string

	for _, token := range tokens {
		// 1. 期日判定 (^)
		if strings.HasPrefix(token, "^") && len(token) > 1 {
			if d, ok := parseDateToken(strings.TrimPrefix(token, "^"), now); ok {
				dueDate = d
				continue
			}
		}

		// 2. 開始日判定 (~)
		if strings.HasPrefix(token, "~") && len(token) > 1 {
			if d, ok := parseDateToken(strings.TrimPrefix(token, "~"), now); ok {
				startDate = d
				continue
			}
		}

		// 3. コンテキスト判定 (#)
		if strings.HasPrefix(token, "#") && len(token) > 1 {
			ctxName := token
			if !strings.HasPrefix(ctxName, "#") {
				ctxName = "#" + ctxName
			}
			exists := false
			for _, c := range contexts {
				if strings.EqualFold(c, ctxName) {
					exists = true
					break
				}
			}
			if !exists {
				contexts = append(contexts, ctxName)
			}
			continue
		}

		// 4. 待っている相手 (@)。複数あれば最初のものを使い、残りはタイトルに残す
		if opts.People && strings.HasPrefix(token, "@") && len(token) > 1 && waitingOn == "" {
			waitingOn = strings.TrimPrefix(token, "@")
			continue
		}

		// 5. 追加先プロジェクト (+)。複数あれば最初のものを使い、残りはタイトルに残す
		if opts.Projects && strings.HasPrefix(token, "+") && len(token) > 1 && projectRef == "" && !numericPlusRegex.MatchString(strings.ToLower(token)) {
			projectRef = strings.TrimPrefix(token, "+")
			projectTok = token
			continue
		}

		// それ以外はタイトルトークン
		titleTokens = append(titleTokens, token)
	}

	cleanTitle := strings.Join(titleTokens, " ")
	if cleanTitle == "" && len(tokens) > 0 {
		cleanTitle = input
	}

	return ParsedTask{
		RawTitle:   input,
		CleanTitle: cleanTitle,
		Contexts:   contexts,
		StartDate:  startDate,
		DueDate:    dueDate,
		WaitingOn:  waitingOn,
		ProjectRef: projectRef,
		ProjectTok: projectTok,
	}
}

// parseDateToken はプレフィックスを除去したトークン文字列を日付（YYYY-MM-DD）に変換します
func parseDateToken(tokenWithoutPrefix string, now time.Time) (*string, bool) {
	tokenLower := strings.ToLower(tokenWithoutPrefix)

	weekdayMap := map[string]time.Weekday{
		"mon": time.Monday, "月": time.Monday,
		"tue": time.Tuesday, "火": time.Tuesday,
		"wed": time.Wednesday, "水": time.Wednesday,
		"thu": time.Thursday, "木": time.Thursday,
		"fri": time.Friday, "金": time.Friday,
		"sat": time.Saturday, "土": time.Saturday,
		"sun": time.Sunday, "日": time.Sunday,
	}

	switch tokenLower {
	case "today", "今日":
		d := now.Format("2006-01-02")
		return &d, true
	case "tomorrow", "明日":
		d := now.AddDate(0, 0, 1).Format("2006-01-02")
		return &d, true
	default:
		// 曜日判定 (e.g. fri, 金)
		if wd, ok := weekdayMap[tokenLower]; ok {
			d := nextWeekday(now, wd).Format("2006-01-02")
			return &d, true
		}
		// YYYY-MM-DD or YYYY/MM/DD
		if m := isoDateRegex.FindStringSubmatch(tokenWithoutPrefix); len(m) == 4 {
			y, _ := strconv.Atoi(m[1])
			mon, _ := strconv.Atoi(m[2])
			day, _ := strconv.Atoi(m[3])
			d := fmt.Sprintf("%04d-%02d-%02d", y, mon, day)
			return &d, true
		}
		// MM-DD or MM/DD (今年、過ぎていれば来年)
		if m := shortDateRegex.FindStringSubmatch(tokenWithoutPrefix); len(m) == 3 {
			mon, _ := strconv.Atoi(m[1])
			day, _ := strconv.Atoi(m[2])
			year := now.Year()
			targetDate := time.Date(year, time.Month(mon), day, 0, 0, 0, 0, now.Location())
			if targetDate.Before(time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())) {
				targetDate = time.Date(year+1, time.Month(mon), day, 0, 0, 0, 0, now.Location())
			}
			d := targetDate.Format("2006-01-02")
			return &d, true
		}
		// +1d, +2w
		if m := plusDaysRegex.FindStringSubmatch(tokenLower); len(m) == 3 {
			num, _ := strconv.Atoi(m[1])
			unit := m[2]
			var targetDate time.Time
			if unit == "d" {
				targetDate = now.AddDate(0, 0, num)
			} else {
				targetDate = now.AddDate(0, 0, num*7)
			}
			d := targetDate.Format("2006-01-02")
			return &d, true
		}
	}

	return nil, false
}

// nextWeekday は次回指定曜日の日付を算出します（当日と同じ曜日の場合は7日後）
func nextWeekday(now time.Time, target time.Weekday) time.Time {
	daysAhead := int(target - now.Weekday())
	if daysAhead <= 0 {
		daysAhead += 7
	}
	return now.AddDate(0, 0, daysAhead)
}
