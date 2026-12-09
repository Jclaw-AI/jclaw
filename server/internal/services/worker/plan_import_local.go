package worker

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	planLocalBulletRe   = regexp.MustCompile(`^[-*+・‧•→>》＞#]+[ \t　]*`)
	planLocalCircledRe  = regexp.MustCompile(`^[\x{2460}-\x{2473}\x{2776}-\x{277F}][ \t　]*`)
	planLocalParenNumRe = regexp.MustCompile(`^[（(][ \t]*\d{1,2}[ \t]*[)）][ \t　]*`)
	planLocalNumRe      = regexp.MustCompile(`^(\d{1,2})([.．、)）:：])([ \t　]*)`)

	planLocalHoursRe = regexp.MustCompile(`(?i)[（(\[【]?[ \t]*(?:约|約|大约|大約)?[ \t]*(\d+(?:\.\d+)?)[ \t]*(个小时|個小時|个钟头|小时|小時|時間|时间|hours|hour|hrs|hr|h)[ \t]*[)）\]】]?`)

	planLocalFullDateRe = regexp.MustCompile(`(20\d{2})[-/.年][ \t]*(\d{1,2})[-/.月][ \t]*(\d{1,2})日?`)

	planLocalShortDateRe = regexp.MustCompile(`(\d{1,2})[-/月][ \t]*(\d{1,2})日?`)

	planLocalCNWeekRe = regexp.MustCompile(`(?:周|週|星期|礼拜|禮拜)[ \t]*([一二三四五六日天])`)

	planLocalJPWeekRe = regexp.MustCompile(`([月火水木金土日])曜日?`)

	planLocalRelDateRe = regexp.MustCompile(`(今天|今日|本日|明天|明日|明日中|后天|後天|明後日|昨天|昨日)`)

	planLocalDescPrefixRe = regexp.MustCompile(`^(?:拍摄要求|拍攝要求|注意事项|注意事項|交付方式|要求|注意|备注|備註|备考|備考|说明|說明|交付|提出|補足|补充|前提|条件|條件)[ \t]*[:：]?`)
	planLocalDescMarkRe   = regexp.MustCompile(`^(?:※|注[:：]|PS[:：]?|ps[:：]?)`)
)

const (
	planLocalNameTrimCut  = " \t\r\n　:：、，,。．.【】[]()（）<>《》-—–~～*#|｜"
	planLocalTitleEdgeCut = " \t\r\n　·・|｜/\\-—–~～:：,，、;；.。"
	planLocalNameDelims   = " \t　:：、，,．.。·・|｜-—–~～【】[]()（）<>《》>："
)

type planLocalName struct {
	raw  string
	key  string
	user string
}

type planLocalParser struct {
	validDate map[string]bool
	weekday   map[rune]string
	years     []string
	dates     []string
	today     string
	names     []planLocalName
}

func planLocalNormalizeName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if strings.ContainsRune(planLocalNameTrimCut, r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func newPlanLocalParser(dates []map[string]string, roster []map[string]string, today string) *planLocalParser {
	p := &planLocalParser{
		validDate: map[string]bool{},
		weekday:   map[rune]string{},
		today:     today,
	}
	jp := map[rune]rune{'月': '一', '火': '二', '水': '三', '木': '四', '金': '五', '土': '六', '日': '日'}
	seenYear := map[string]bool{}
	for _, d := range dates {
		date := strings.TrimSpace(d["date"])
		if date == "" {
			continue
		}
		p.validDate[date] = true
		p.dates = append(p.dates, date)
		if len(date) >= 4 && !seenYear[date[:4]] {
			seenYear[date[:4]] = true
			p.years = append(p.years, date[:4])
		}

		for _, r := range d["weekday"] {
			if !strings.ContainsRune("一二三四五六日天", r) {
				continue
			}
			p.weekday[r] = date
			if r == '日' || r == '天' {
				p.weekday['日'] = date
				p.weekday['天'] = date
			}
			for j, c := range jp {
				if c == r || (c == '日' && (r == '日' || r == '天')) {
					p.weekday[j] = date
				}
			}
			break
		}
	}
	for _, m := range roster {
		user := normalizeUsername(m["username"])
		if user == "" {
			continue
		}
		for _, raw := range []string{m["display_name"], m["username"]} {
			raw = strings.TrimSpace(raw)
			key := planLocalNormalizeName(raw)
			if raw == "" || key == "" {
				continue
			}
			p.names = append(p.names, planLocalName{raw: raw, key: key, user: user})
		}
	}

	for i := 1; i < len(p.names); i++ {
		for j := i; j > 0 && len([]rune(p.names[j].raw)) > len([]rune(p.names[j-1].raw)); j-- {
			p.names[j], p.names[j-1] = p.names[j-1], p.names[j]
		}
	}
	return p
}

func (p *planLocalParser) matchWholeLineName(line string) (string, bool) {
	key := planLocalNormalizeName(line)
	if key == "" {
		return "", false
	}
	for _, n := range p.names {
		if n.key == key {
			return n.user, true
		}
	}
	return "", false
}

func (p *planLocalParser) findDate(s string) (date string, start, end int, ok bool) {
	type hit struct {
		date string
		s, e int
	}
	hits := make([]hit, 0, 4)
	if loc := planLocalFullDateRe.FindStringSubmatchIndex(s); loc != nil {
		y := s[loc[2]:loc[3]]
		m := s[loc[4]:loc[5]]
		d := s[loc[6]:loc[7]]
		hits = append(hits, hit{date: planLocalMakeDate(y, m, d), s: loc[0], e: loc[1]})
	}
	if loc := planLocalCNWeekRe.FindStringSubmatchIndex(s); loc != nil {
		r, _ := utf8.DecodeRuneInString(s[loc[2]:loc[3]])
		hits = append(hits, hit{date: p.weekday[r], s: loc[0], e: loc[1]})
	}
	if loc := planLocalJPWeekRe.FindStringSubmatchIndex(s); loc != nil {
		r, _ := utf8.DecodeRuneInString(s[loc[2]:loc[3]])
		hits = append(hits, hit{date: p.weekday[r], s: loc[0], e: loc[1]})
	}
	if loc := planLocalRelDateRe.FindStringSubmatchIndex(s); loc != nil {
		hits = append(hits, hit{date: p.relativeDate(s[loc[2]:loc[3]]), s: loc[0], e: loc[1]})
	}
	if loc := planLocalShortDateRe.FindStringSubmatchIndex(s); loc != nil {
		m := s[loc[2]:loc[3]]
		d := s[loc[4]:loc[5]]
		for _, y := range p.years {
			if cand := planLocalMakeDate(y, m, d); p.validDate[cand] {
				hits = append(hits, hit{date: cand, s: loc[0], e: loc[1]})
				break
			}
		}
	}
	for _, h := range hits {
		if h.date == "" || !p.validDate[h.date] {
			continue
		}
		if !ok || h.s < start {
			date, start, end, ok = h.date, h.s, h.e, true
		}
	}
	return date, start, end, ok
}

func (p *planLocalParser) relativeDate(word string) string {
	offset := 0
	switch word {
	case "今天", "今日", "本日":
		offset = 0
	case "明天", "明日", "明日中":
		offset = 1
	case "后天", "後天", "明後日":
		offset = 2
	case "昨天", "昨日":
		offset = -1
	default:
		return ""
	}
	for i, d := range p.dates {
		if d != p.today {
			continue
		}
		if j := i + offset; j >= 0 && j < len(p.dates) {
			return p.dates[j]
		}
		return ""
	}
	return ""
}

func planLocalMakeDate(y, m, d string) string {
	mi, err1 := strconv.Atoi(strings.TrimSpace(m))
	di, err2 := strconv.Atoi(strings.TrimSpace(d))
	if err1 != nil || err2 != nil || mi < 1 || mi > 12 || di < 1 || di > 31 {
		return ""
	}
	t, err := time.Parse("2006-01-02", strings.TrimSpace(y)+"-"+twoDigit(mi)+"-"+twoDigit(di))
	if err != nil {
		return ""
	}
	return t.Format("2006-01-02")
}

func twoDigit(v int) string {
	if v < 10 {
		return "0" + strconv.Itoa(v)
	}
	return strconv.Itoa(v)
}

func planLocalStripListPrefix(s string) (string, bool) {
	marked := false
	for i := 0; i < 2; i++ {
		trimmed := strings.TrimLeft(s, " \t　")
		before := trimmed
		if loc := planLocalCircledRe.FindStringIndex(trimmed); loc != nil {
			trimmed = trimmed[loc[1]:]
		} else if loc := planLocalParenNumRe.FindStringIndex(trimmed); loc != nil {
			trimmed = trimmed[loc[1]:]
		} else if m := planLocalNumRe.FindStringSubmatchIndex(trimmed); m != nil {
			sep := trimmed[m[4]:m[5]]
			rest := trimmed[m[1]:]
			nextDigit := rest != "" && rest[0] >= '0' && rest[0] <= '9'
			if !((sep == "." || sep == "．") && nextDigit) {
				trimmed = rest
			}
		} else if loc := planLocalBulletRe.FindStringIndex(trimmed); loc != nil {
			trimmed = trimmed[loc[1]:]
		}
		if trimmed == before {
			return trimmed, marked
		}
		marked = true
		s = trimmed
	}
	return strings.TrimLeft(s, " \t　"), marked
}

func planLocalExtractHours(s string) (string, float64) {
	for _, m := range planLocalHoursRe.FindAllStringSubmatchIndex(s, -1) {

		if m[1] < len(s) {
			r, _ := utf8.DecodeRuneInString(s[m[1]:])
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
				continue
			}
		}
		v, err := strconv.ParseFloat(s[m[2]:m[3]], 64)
		if err != nil || v <= 0 || v > 24 {
			continue
		}
		return s[:m[0]] + s[m[1]:], v
	}
	return s, 0
}

func (p *planLocalParser) stripInlineName(s string) (string, string) {
	low := strings.ToLower(s)
	for _, n := range p.names {
		ln := strings.ToLower(n.raw)

		for _, open := range []string{"", "【", "[", "（", "("} {
			if !strings.HasPrefix(low, open+ln) {
				continue
			}
			rest := s[len(open)+len(ln):]
			if rest == "" {
				continue
			}
			r, _ := utf8.DecodeRuneInString(rest)
			if open == "" && !strings.ContainsRune(planLocalNameDelims, r) {
				continue
			}
			left := strings.TrimLeft(rest, planLocalNameDelims)
			if left == "" {
				continue
			}
			return left, n.user
		}

		for _, close := range []string{"", "】", "]", "）", ")"} {
			if !strings.HasSuffix(low, ln+close) {
				continue
			}
			head := s[:len(s)-len(ln)-len(close)]
			trimmed := strings.TrimRight(head, planLocalNameDelims)
			if trimmed == "" || trimmed == head {
				continue
			}
			return trimmed, n.user
		}
	}
	return s, ""
}

func planLocalTrimTitle(s string) string {
	prev := ""
	for s != prev {
		prev = s
		s = strings.Trim(s, planLocalTitleEdgeCut)
		for _, pair := range []string{"（）", "()", "【】", "[]", "()", "「」", "《》"} {
			s = strings.ReplaceAll(s, pair, "")
		}
		s = strings.Trim(s, planLocalTitleEdgeCut)
	}
	return s
}

func planLocalIsDescLine(raw, trimmed string, marked bool) bool {
	if marked {
		return false
	}
	if planLocalDescMarkRe.MatchString(trimmed) {
		return true
	}
	if loc := planLocalDescPrefixRe.FindStringIndex(trimmed); loc != nil {
		return true
	}

	if raw != "" && (raw[0] == ' ' || raw[0] == '\t') {
		return true
	}
	if strings.HasPrefix(raw, "　") {
		return true
	}
	return false
}

func parsePlanTextLocally(text string, dates []map[string]string, roster []map[string]string) []planImportItem {
	return parsePlanTextLocallyAt(text, dates, roster, workerLocalToday(time.Now()))
}

func parsePlanTextLocallyAt(text string, dates []map[string]string, roster []map[string]string, today string) []planImportItem {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	if strings.TrimSpace(text) == "" {
		return nil
	}
	p := newPlanLocalParser(dates, roster, today)

	out := make([]planImportItem, 0, 16)
	currentUser := ""
	currentDate := ""
	last := -1
	lastMarked := false

	appendDesc := func(idx int, line string) {
		line = strings.TrimRight(line, " \t　")
		if idx < 0 || strings.TrimSpace(line) == "" {
			return
		}
		line = strings.TrimLeft(line, " \t　")
		if out[idx].Description == "" {
			out[idx].Description = line
			return
		}
		out[idx].Description += "\n" + line
	}

	for _, raw := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		body, marked := planLocalStripListPrefix(raw)
		body = strings.TrimSpace(body)

		if planLocalIsDescLine(raw, trimmed, marked) {
			if last >= 0 {
				appendDesc(last, trimmed)
			}
			continue
		}

		if user, ok := p.matchWholeLineName(trimmed); ok {
			currentUser = user
			last, lastMarked = -1, false
			continue
		}

		if date, s, e, ok := p.findDate(trimmed); ok {
			if planLocalTrimTitle(trimmed[:s]+trimmed[e:]) == "" {
				currentDate = date
				last, lastMarked = -1, false
				continue
			}
		}

		if last >= 0 && lastMarked && !marked && len([]rune(body)) > 6 {
			if _, h := planLocalExtractHours(body); h == 0 {
				if _, dOK := p.dateOnlyCheck(body); !dOK {
					appendDesc(last, trimmed)
					continue
				}
			}
		}

		title := body
		itemDate := currentDate
		if date, s, e, ok := p.findDate(title); ok {
			itemDate = date
			title = title[:s] + title[e:]
		}
		title, hours := planLocalExtractHours(title)
		target := currentUser
		if stripped, user := p.stripInlineName(title); user != "" {
			title, target = stripped, user
		}
		title = planLocalTrimTitle(title)
		if title == "" {
			continue
		}
		if hours <= 0 {
			hours = planTimelineDefaultHours
		}
		out = append(out, planImportItem{
			TargetUser:    target,
			Title:         title,
			PlanDate:      itemDate,
			EstimateHours: hours,
			PlanKind:      "routine",
			ValueLevel:    "normal",
		})
		last, lastMarked = len(out)-1, marked
		if len(out) >= planImportMaxItems {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (p *planLocalParser) dateOnlyCheck(s string) (string, bool) {
	date, _, _, ok := p.findDate(s)
	return date, ok
}
