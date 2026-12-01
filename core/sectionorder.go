package core

import (
	"sort"
	"strconv"
	"strings"
	"unicode"

	"9itchi-resume-api/models/api"
)

// sectionHeadings are lowercase words that name a section heading in a French, English or Arabic CV. A word matches at
// the start of a word of the heading ("formation" matches "formations", not "informations"); when several match, the one
// written first wins, so "certifications and publications" is certifications, "stages et projets" is experience and
// "programming languages" is skills.
var sectionHeadings = []struct {
	key   string
	words []string
}{
	{"certifications", []string{"certification", "certificat", "licenses", "الشهادات"}},
	{"projects", []string{"project", "projet", "réalisation", "المشاريع"}},
	{"experience", []string{"experience", "expérience", "employment", "work history", "work experience", "internship", "stage", "career", "carrière", "parcours professionnel", "الخبرة", "الخبرات"}},
	{"education", []string{"education", "éducation", "formation", "études", "etudes", "academic background", "parcours académique", "cursus", "scolarité", "diplôme", "التعليم", "التكوين"}},
	{"skills", []string{"skill", "compétence", "competence", "programming language", "langage", "tools", "outils", "technologies", "tech stack", "savoir-faire", "aptitude", "المهارات"}},
	{"languages", []string{"language", "langue", "اللغات"}},
	{"summary", []string{"summary", "profile", "profil", "about me", "à propos", "objective", "objectif", "نبذة", "الملخص"}},
}

// maxHeadingWords bounds the length of a heading line: longer lines are content that happens to use a heading word.
const maxHeadingWords = 4

// InferSectionOrder returns the section keys (see api.SectionKeys, extras as "extra:N") in the order their headings
// appear in the text of the uploaded CV, so the imported CV keeps the student's order. A section placed by an upper-case
// heading ignores earlier mixed-case lines (a "Project Manager" title above "PROJECTS"); a summary without a heading is
// the intro paragraph, so it goes first. It returns nil when fewer than two headings are found; sections it does not
// find are placed by ResumeContent.SectionOrder after the found ones.
func InferSectionOrder(text string, c api.ResumeContent) []string {
	first, firstCaps := map[string]int{}, map[string]int{}
	for i, line := range strings.Split(text, "\n") {
		h, caps := headingText(line)
		if h == "" {
			continue
		}
		key := headingKey(h, c.Extra)
		if key == "" {
			continue
		}
		if _, seen := first[key]; !seen {
			first[key] = i
		}
		if _, seen := firstCaps[key]; caps && !seen {
			firstCaps[key] = i
		}
	}
	if len(first) < 2 {
		return nil
	}
	pos := first
	for k, i := range firstCaps {
		pos[k] = i
	}
	if _, found := pos["summary"]; !found && strings.TrimSpace(c.Summary) != "" {
		pos["summary"] = -1
	}
	keys := make([]string, 0, len(pos))
	for k := range pos {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(a, b int) bool { return pos[keys[a]] < pos[keys[b]] })
	return keys
}

// headingText returns the line lowercased when it can be a section heading (a few words, no digits, e-mail or link, not
// a sentence), or "", and whether it is written in upper case. Letter-spaced headings ("E X P É R I E N C E") are joined.
func headingText(line string) (string, bool) {
	line = joinSpacedLetters(strings.TrimSpace(strings.Trim(strings.TrimSpace(line), ":•-–—|")))
	if line == "" || len(strings.Fields(line)) > maxHeadingWords || strings.HasSuffix(line, ".") || strings.HasSuffix(line, ",") {
		return "", false
	}
	lower := strings.ToLower(line)
	if strings.Contains(line, "@") || strings.Contains(lower, "linkedin") || strings.Contains(lower, "github") ||
		strings.Contains(lower, "http") || strings.Contains(lower, "www.") {
		return "", false
	}
	cased := false
	for _, r := range line {
		if unicode.IsDigit(r) {
			return "", false
		}
		if unicode.IsLetter(r) && !cased {
			if unicode.IsLower(r) {
				return "", false // a heading starts with a capital (or a letter without case, as in Arabic)
			}
			cased = unicode.IsUpper(r)
		}
	}
	return lower, cased && strings.ToUpper(line) == line
}

// joinSpacedLetters turns a letter-spaced heading, where every word is a single letter, back into words: runs of two or
// more spaces separate the words, single spaces the letters.
func joinSpacedLetters(line string) string {
	fields := strings.Fields(line)
	if len(fields) < 3 {
		return line
	}
	for _, f := range fields {
		if len([]rune(f)) != 1 {
			return line
		}
	}
	words := strings.Split(line, "  ")
	out := make([]string, 0, len(words))
	for _, w := range words {
		if w = strings.ReplaceAll(w, " ", ""); w != "" {
			out = append(out, w)
		}
	}
	return strings.Join(out, " ")
}

// headingKey maps a heading to its section key: an extra section titled exactly like it (the parser keeps the heading
// as the title), then the known heading word written first, then an extra section whose title it contains.
func headingKey(h string, extra []api.ExtraSection) string {
	titles := make([]string, len(extra))
	for i, e := range extra {
		titles[i] = strings.ToLower(strings.TrimSpace(e.Title))
		if titles[i] == h {
			return "extra:" + strconv.Itoa(i)
		}
	}
	key, at := "", len(h)
	for _, s := range sectionHeadings {
		for _, w := range s.words {
			if i := wordIndex(h, w); i >= 0 && i < at {
				key, at = s.key, i
			}
		}
	}
	if key != "" {
		return key
	}
	for i, t := range titles {
		if len([]rune(t)) >= 4 && strings.Contains(h, t) {
			return "extra:" + strconv.Itoa(i)
		}
	}
	return ""
}

// wordIndex returns the byte index of the first occurrence of w in h that starts a word, or -1.
func wordIndex(h, w string) int {
	for from := 0; from < len(h); {
		i := strings.Index(h[from:], w)
		if i < 0 {
			return -1
		}
		i += from
		if i == 0 {
			return 0
		}
		if r := lastRune(h[:i]); !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return i
		}
		from = i + len(w)
	}
	return -1
}

func lastRune(s string) rune {
	r := []rune(s)
	return r[len(r)-1]
}
