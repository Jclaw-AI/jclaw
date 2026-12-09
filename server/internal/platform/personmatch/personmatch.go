package personmatch

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/Jclaw-AI/jclaw/server/internal/platform/textnorm"
)

var nameVariants = map[rune]rune{
	'岡': '冈', '沢': '泽', '辺': '边', '邊': '边', '邉': '边', '斉': '齐', '齊': '齐', '浜': '滨',
	'濱': '滨', '桜': '樱', '櫻': '樱', '広': '广', '廣': '广', '竜': '龙', '島': '岛', '嶋': '岛',
	'嶌': '岛', '関': '关', '恵': '惠', '栄': '荣', '榮': '荣', '実': '实', '實': '实', '亜': '亚',
	'亞': '亚', '黒': '黑', '徳': '德', '剣': '剑', '劍': '剑', '県': '县', '縣': '县', '髙': '高',
	'﨑': '崎', '嵜': '崎', '瀬': '濑', '瀨': '濑', '増': '增', '渋': '涩', '澁': '涩', '遙': '遥',
	'條': '条', '絵': '绘', '繪': '绘', '紀': '纪', '貴': '贵', '輔': '辅', '眞': '真', '尋': '寻',
	'樹': '树', '鈴': '铃', '橋': '桥', '槗': '桥', '鳥': '鸟', '長': '长', '門': '门', '間': '间',
	'開': '开', '聖': '圣', '優': '优', '豊': '丰', '鉄': '铁', '綾': '绫', '紗': '纱', '織': '织',
	'絢': '绚', '結': '结', '緑': '绿', '線': '线', '練': '练', '總': '总', '総': '总', '順': '顺',
	'須': '须', '頼': '赖', '顕': '显', '顯': '显', '飯': '饭', '駿': '骏',
}

var honorifics = []string{"さん", "さま", "様", "くん", "君", "ちゃん", "先生", "殿", "氏", "老师", "同学", "桑",
	"-san", "san", "-sama", "sama", "-kun", "-chan"}

func Fold(value string) string {
	value = norm.NFKC.String(strings.TrimSpace(value))
	value = textnorm.ToSimplified(strings.ToLower(value))
	var b strings.Builder
	b.Grow(len(value))
	for _, r := range value {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) || r == '・' || r == '·' {
			continue
		}
		if folded, ok := nameVariants[r]; ok {
			r = folded
		}
		if r >= 'ァ' && r <= 'ヶ' {
			r -= 0x60
		}
		b.WriteRune(r)
	}
	return b.String()
}

func StripHonorific(query string) string {
	query = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(query), "@"))
	query = strings.TrimSpace(strings.TrimPrefix(query, "＠"))
	lower := strings.ToLower(query)
	for _, suffix := range honorifics {
		if strings.HasSuffix(lower, suffix) && len([]rune(query)) > len([]rune(suffix)) {
			rest := strings.TrimSpace(query[:len(query)-len(suffix)])

			if (suffix == "san" || suffix == "sama") && !strings.HasSuffix(query[:len(query)-len(suffix)], " ") {
				continue
			}
			if rest != "" {
				return rest
			}
		}
	}
	return query
}

type names struct {
	account string
	full    []string
	short   []string
}

func namesOf(username, displayName string) names {
	n := names{account: Fold(username)}
	seen := map[string]bool{"": true, n.account: true}
	add := func(list *[]string, alias string) {
		alias = Fold(alias)
		if seen[alias] {
			return
		}
		seen[alias] = true
		*list = append(*list, alias)
	}
	name := strings.TrimSpace(norm.NFKC.String(displayName))
	base := stripParen(name)
	add(&n.full, name)
	add(&n.full, base)
	parts := strings.Fields(base)
	if len(parts) == 2 && isHanOrKana(parts[0]) && isHanOrKana(parts[1]) {

		add(&n.short, parts[0])
		add(&n.short, parts[1])
	}
	compact := []rune(strings.Join(parts, ""))
	if len(compact) >= 2 && len(compact) <= 4 && isAllHan(compact) {
		surname := string(compact[0])
		if len(parts) == 2 {
			surname = parts[0]
		}
		if len([]rune(surname)) == 1 {
			add(&n.short, "小"+surname)
			add(&n.short, "老"+surname)
		}
		if len(compact) >= 3 && len(parts) != 2 {
			add(&n.short, string(compact[1:]))
		}
		if len(compact) == 4 && len(parts) != 2 {
			add(&n.short, string(compact[:2]))
		}
	}
	return n
}

func Aliases(username, displayName string) []string {
	n := namesOf(username, displayName)
	out := []string{}
	if n.account != "" {
		out = append(out, n.account)
	}
	out = append(out, n.full...)
	return append(out, n.short...)
}

func Score(query, username, displayName string) int {
	q := Fold(StripHonorific(query))
	if q == "" {
		return 0
	}
	n := namesOf(username, displayName)
	if q == n.account {
		return 100
	}
	for _, full := range n.full {
		if q == full {
			return 100
		}
	}
	for _, alias := range n.short {
		if q == alias {
			return 90
		}
	}
	if len([]rune(q)) >= 2 {
		if n.account != "" && strings.Contains(n.account, q) {
			return 70
		}
		for _, full := range n.full {
			if strings.Contains(full, q) {
				return 70
			}
		}
	}
	for _, full := range n.full {
		if len([]rune(full)) >= 2 && strings.Contains(q, full) {
			return 55
		}
	}
	return 0
}

func MentionedIn(text, username, displayName string) bool {
	folded := Fold(text)
	if folded == "" {
		return false
	}
	n := namesOf(username, displayName)
	for _, alias := range append(append([]string{}, n.full...), n.short...) {

		if (len([]rune(alias)) >= 2 && hasNonASCII(alias) || len(alias) >= 4) && strings.Contains(folded, alias) {
			return true
		}
	}
	account := n.account
	if len(account) < 3 {
		return false
	}
	for _, word := range strings.FieldsFunc(strings.ToLower(norm.NFKC.String(text)), func(r rune) bool {
		return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9') && r != '_' && r != '-' && r != '.'
	}) {
		if Fold(word) == account {
			return true
		}
	}
	return false
}

func stripParen(name string) string {
	for _, open := range []string{"(", "（"} {
		if i := strings.Index(name, open); i >= 0 {
			name = name[:i]
		}
	}
	return strings.TrimSpace(name)
}

func isAllHan(runes []rune) bool {
	for _, r := range runes {
		if !unicode.Is(unicode.Han, r) {
			return false
		}
	}
	return len(runes) > 0
}

func isHanOrKana(value string) bool {
	for _, r := range value {
		if !unicode.Is(unicode.Han, r) && !unicode.Is(unicode.Hiragana, r) && !unicode.Is(unicode.Katakana, r) {
			return false
		}
	}
	return value != ""
}

func hasNonASCII(value string) bool {
	for _, r := range value {
		if r > unicode.MaxASCII {
			return true
		}
	}
	return false
}
