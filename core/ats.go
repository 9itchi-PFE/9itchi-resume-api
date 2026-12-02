package core

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"9itchi-resume-api/models/api"

	"github.com/ledongthuc/pdf"
	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"
)

// ATS rule statuses: fix counts as a point to correct, tip depends on where the student applies.
const (
	RuleOK  = "ok"
	RuleFix = "fix"
	RuleTip = "tip"
	// RuleLocked: the student's plan does not show this rule; nothing is said of how the CV does on it.
	RuleLocked = "locked"
)

// ATSGroups lists the groups of the diagnosis, in screen order.
var ATSGroups = []string{"contact", "summary", "experience", "education", "skills", "layout", "file"}

// LockGroups hides the rules of the groups a plan does not show: their status becomes "locked" and what they
// found is removed. The totals stay those of the whole CV, so the student knows how much is left to see.
func LockGroups(res api.ATSCheckResponse, shows func(group string) bool) api.ATSCheckResponse {
	locked := []string{}
	for _, g := range ATSGroups {
		if !shows(g) {
			locked = append(locked, g)
		}
	}
	res.LockedGroups = locked
	if len(locked) == 0 {
		return res
	}
	rules := make([]api.ATSRuleResult, len(res.Rules))
	for i, r := range res.Rules {
		if !shows(r.Group) {
			r = api.ATSRuleResult{ID: r.ID, Group: r.Group, Status: RuleLocked}
		}
		rules[i] = r
	}
	res.Rules = rules
	return res
}

// ATSInput is what the 24 rules look at.
type ATSInput struct {
	Content api.ResumeContent
	// Language is the CV's language (fr, en, ar) if known; TargetLanguage is the company's, if the student said it.
	Language       string
	TargetLanguage string
	// ExportFilename is the name exports get (prenom_nom.pdf), empty when the CV has no name.
	ExportFilename string
	// Rendered is the CV rendered as PDF by the current template (page count and size).
	Rendered []byte
}

// RuleIDs lists the 24 rules in screen order (4.2 "Vérification du CV"). Texts live in the client (fr, en, ar).
var RuleIDs = []string{
	"contact_details", "no_personal_details", "profile_links", "photo",
	"summary",
	"action_verbs", "quantified_results", "short_bullets", "no_first_person", "number_style", "reverse_chronological",
	"graduation_year", "gpa", "local_diplomas",
	"no_skill_ratings", "relevant_skills", "certifications",
	"one_page", "fonts", "colors", "bold_titles",
	"file_name", "pdf_size", "company_language",
}

var ruleGroups = map[string]string{
	"contact_details": "contact", "no_personal_details": "contact", "profile_links": "contact", "photo": "contact",
	"summary":      "summary",
	"action_verbs": "experience", "quantified_results": "experience", "short_bullets": "experience",
	"no_first_person": "experience", "number_style": "experience", "reverse_chronological": "experience",
	"graduation_year": "education", "gpa": "education", "local_diplomas": "education",
	"no_skill_ratings": "skills", "relevant_skills": "skills", "certifications": "skills",
	"one_page": "layout", "fonts": "layout", "colors": "layout", "bold_titles": "layout",
	"file_name": "file", "pdf_size": "file", "company_language": "file",
}

// CheckATS runs the 24 rules. Where (a JSON path such as experience[0].description[1]) and Was point at the
// first offending text so the client can highlight it and ask ai-api for a rewrite; Findings lists every offending
// line of the rules that look at lines. Now is set only when the fix is mechanical (the file name).
func CheckATS(in ATSInput) api.ATSCheckResponse {
	c := in.Content
	results := map[string]api.ATSRuleResult{}
	set := func(id, status string, finding *api.ATSFinding) {
		r := api.ATSRuleResult{ID: id, Group: ruleGroups[id], Status: status}
		if finding != nil && status == RuleFix {
			r.Where, r.Was, r.Now = finding.Where, finding.Was, finding.Now
		}
		results[id] = r
	}
	okOr := func(id string, f *api.ATSFinding) {
		if f == nil {
			set(id, RuleOK, nil)
		} else {
			set(id, RuleFix, f)
		}
	}
	// okOrAll is okOr for the rules that look at lines: every offending line is listed so the student sees them at once.
	okOrAll := func(id string, fs []api.ATSFinding) {
		if len(fs) == 0 {
			set(id, RuleOK, nil)
			return
		}
		set(id, RuleFix, &fs[0])
		r := results[id]
		r.Findings = fs
		results[id] = r
	}

	// Contact
	var missing []string
	if strings.TrimSpace(c.Contact.Phone) == "" {
		missing = append(missing, "phone")
	}
	if strings.TrimSpace(c.Contact.Email) == "" {
		missing = append(missing, "email")
	}
	if strings.TrimSpace(c.Contact.Location) == "" {
		missing = append(missing, "location")
	}
	if len(missing) > 0 {
		okOr("contact_details", &api.ATSFinding{Where: "contact." + missing[0], Was: strings.Join(missing, ",")})
	} else {
		okOr("contact_details", nil)
	}
	okOrAll("no_personal_details", allMatches(c, personalDetails))
	if len(c.Contact.Links) == 0 {
		okOr("profile_links", &api.ATSFinding{Where: "contact.links"})
	} else {
		okOr("profile_links", nil)
	}
	set("photo", RuleTip, nil)

	// Summary: two to five lines, roughly 80 to 500 characters.
	sum := strings.TrimSpace(c.Summary)
	if n := len([]rune(sum)); n < 80 || n > 500 {
		okOr("summary", &api.ATSFinding{Where: "summary", Was: sum})
	} else {
		okOr("summary", nil)
	}

	// Experience bullets
	okOrAll("action_verbs", allBullets(c, func(b string) bool { return !startsWithPastVerb(b) }))
	without, need := quantified(c)
	okOrAll("quantified_results", without)
	if r := results["quantified_results"]; r.Status == RuleFix && need < len(without) {
		r.Need = need
		results["quantified_results"] = r
	}
	okOrAll("short_bullets", allBullets(c, func(b string) bool { return len([]rune(b)) > MaxBulletRunes }))
	firstPersonLines := allBullets(c, hasFirstPerson)
	if hasFirstPerson(sum) {
		firstPersonLines = append(firstPersonLines, api.ATSFinding{Where: "summary", Was: sum})
	}
	okOrAll("no_first_person", firstPersonLines)
	okOrAll("number_style", allBullets(c, badNumberStyle))
	okOr("reverse_chronological", chronology(c))

	// Education
	okOr("graduation_year", graduation(c))
	set("gpa", RuleTip, nil)
	set("local_diplomas", RuleTip, nil)

	// Skills
	okOrAll("no_skill_ratings", ratings(c))
	if n := len(c.AllSkills()); n == 0 || n > 20 {
		okOr("relevant_skills", &api.ATSFinding{Where: "skills", Was: strconv.Itoa(n)})
	} else {
		okOr("relevant_skills", nil)
	}
	if len(c.Certifications) == 0 {
		okOr("certifications", &api.ATSFinding{Where: "certifications"})
	} else {
		okOr("certifications", nil)
	}

	// Layout: fonts, colours and bold are guaranteed by every 9itchi template.
	pages := pageCount(in.Rendered)
	if pages > 1 {
		okOr("one_page", &api.ATSFinding{Where: "layout", Was: strconv.Itoa(pages)})
	} else {
		okOr("one_page", nil)
	}
	set("fonts", RuleOK, nil)
	set("colors", RuleOK, nil)
	set("bold_titles", RuleTip, nil)

	// File
	if in.ExportFilename == "" {
		okOr("file_name", &api.ATSFinding{Where: "contact.name"})
	} else {
		set("file_name", RuleOK, nil)
		r := results["file_name"]
		r.Now = in.ExportFilename
		results["file_name"] = r
	}
	if len(in.Rendered) >= 1<<20 {
		okOr("pdf_size", &api.ATSFinding{Where: "layout", Was: strconv.Itoa(len(in.Rendered))})
	} else {
		okOr("pdf_size", nil)
	}
	switch {
	case in.TargetLanguage == "":
		set("company_language", RuleTip, nil)
	case in.Language != "" && in.Language != in.TargetLanguage:
		okOr("company_language", &api.ATSFinding{Where: "language", Was: in.Language, Now: in.TargetLanguage})
	default:
		okOr("company_language", nil)
	}

	resp := api.ATSCheckResponse{Total: len(RuleIDs), Pages: pages, Rules: make([]api.ATSRuleResult, 0, len(RuleIDs))}
	for _, id := range RuleIDs {
		r := results[id]
		if r.Status != RuleFix {
			resp.Passed++
		}
		resp.Rules = append(resp.Rules, r)
	}
	resp.ToFix = resp.Total - resp.Passed
	return resp
}

// bullets walks experience then project descriptions with their JSON path.
func bullets(c api.ResumeContent, fn func(path, text string) bool) {
	walk := func(section string, i int, lines []string) bool {
		for j, d := range lines {
			if strings.TrimSpace(d) == "" {
				continue
			}
			if fn(fmt.Sprintf("%s[%d].description[%d]", section, i, j), strings.TrimSpace(d)) {
				return true
			}
		}
		return false
	}
	for i, e := range c.Experience {
		if walk("experience", i, e.Description) {
			return
		}
	}
	for i, p := range c.Projects {
		if walk("projects", i, p.Description) {
			return
		}
	}
}

// MaxBulletRunes is the longest line rule short_bullets accepts: two lines of the CV.
const MaxBulletRunes = 200

// allBullets lists every experience or project line that breaks a rule, in CV order.
func allBullets(c api.ResumeContent, bad func(string) bool) []api.ATSFinding {
	var fs []api.ATSFinding
	bullets(c, func(path, text string) bool {
		if bad(text) {
			fs = append(fs, api.ATSFinding{Where: path, Was: text})
		}
		return false
	})
	return fs
}

var (
	personalDetails = regexp.MustCompile(`(?i)\b(\d{2}\s*ans\b|years?\s+old|n[ée]e?\s+le\b|date\s+de\s+naissance|date\s+of\s+birth|nationalit[ée]|nationality|mari[ée]e?\b|c[ée]libataire|married\b|single\b|divorc)`)
	firstPerson     = regexp.MustCompile(`(?i)(^|[^\pL])(je|j'|j’|moi|mon|ma|mes|i|my|me)([^\pL]|$)`)
	digitRe         = regexp.MustCompile(`\d`)
	// a lone digit 1-9 followed by a word ("4 développeurs"); a unit after it ("2 sec") is a measure, not a count
	smallDigit = regexp.MustCompile(`(^|[\s(])[1-9]\s+(\pL{3,})`)
	bigWords   = regexp.MustCompile(`(?i)\b(dix|onze|douze|treize|quatorze|quinze|seize|vingt|trente|quarante|cinquante|soixante|septante|nonante|cent|mille|million|ten|eleven|twelve|thirteen|fourteen|fifteen|sixteen|seventeen|eighteen|nineteen|twenty|thirty|forty|fifty|sixty|seventy|eighty|ninety|hundred|thousand|million)s?\b`)
	ratingRe   = regexp.MustCompile(`[★☆●○◉◯■□]|\d+\s*/\s*(5|10)\b|\d+\s*%`)
	yearRe     = regexp.MustCompile(`(19|20)\d{2}`)
)

// allMatches lists the summary and every line the pattern matches.
func allMatches(c api.ResumeContent, re *regexp.Regexp) []api.ATSFinding {
	var fs []api.ATSFinding
	if re.MatchString(c.Summary) {
		fs = append(fs, api.ATSFinding{Where: "summary", Was: c.Summary})
	}
	return append(fs, allBullets(c, re.MatchString)...)
}

func hasFirstPerson(s string) bool { return firstPerson.MatchString(s) }

// units are words after a small figure that make it a measure ("2 sec", "3 ans", "5 years"), kept in digits.
var units = map[string]bool{
	"sec": true, "secs": true, "second": true, "seconds": true, "seconde": true, "secondes": true, "min": true, "mins": true,
	"minute": true, "minutes": true, "hour": true, "hours": true, "heure": true, "heures": true, "day": true, "days": true,
	"jour": true, "jours": true, "week": true, "weeks": true, "semaine": true, "semaines": true, "month": true, "months": true,
	"mois": true, "year": true, "years": true, "ans": true, "année": true, "années": true, "times": true, "fois": true,
	"percent": true, "pourcent": true, "points": true, "point": true, "stars": true, "étoiles": true,
}

func badNumberStyle(s string) bool {
	if bigWords.MatchString(s) {
		return true
	}
	for _, m := range smallDigit.FindAllStringSubmatch(s, -1) {
		if !units[strings.ToLower(m[2])] {
			return true
		}
	}
	return false
}

// quantified fails when fewer than half of the bullets contain a figure, listing every line without one and how
// many of them need a figure for the rule to pass.
func quantified(c api.ResumeContent) ([]api.ATSFinding, int) {
	total, with := 0, 0
	var without []api.ATSFinding
	bullets(c, func(path, text string) bool {
		total++
		if digitRe.MatchString(text) || strings.Contains(text, "[NOMBRE]") || strings.Contains(text, "[NUMBER]") {
			with++
		} else {
			without = append(without, api.ATSFinding{Where: path, Was: text})
		}
		return false
	})
	if total == 0 {
		return []api.ATSFinding{{Where: "experience"}}, 1
	}
	if with*2 >= total {
		return nil, 0
	}
	// Only need lines must get a figure: list first the ones a figure suits (the client asks the AI for those
	// first), so a CV of 30 bullets gets its figures where they mean something, not on every line in order.
	sort.SliceStable(without, func(i, j int) bool { return measurability(without[i].Was) > measurability(without[j].Was) })
	return without, (total+1)/2 - with
}

// measurableStems are words (lower case, no accents, as prefixes) of what a figure naturally measures in a CV line:
// a change (reduced, improved, automated), a scale (deployed, migrated, served) or a countable work (data, requests).
var measurableStems = []string{
	"optimi", "redui", "reduc", "amelio", "improv", "accele", "speed", "automati", "augment", "increas", "diminu",
	"decreas", "migr", "deploy", "deplo", "scal", "perform", "latenc", "temps", "time", "donnee", "data", "requete",
	"request", "utilisat", "user", "client", "serveur", "server", "pipeline", "transaction", "cout", "cost", "vente",
	"sales", "trait", "process", "economi", "sav", "gagn",
}

// measurability scores how naturally a figure fits a line: one point per measurable word, one for a line long enough
// to carry a result (60 characters). Ties keep the CV's order.
func measurability(text string) int {
	folded, _, _ := transform.String(transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC), strings.ToLower(text))
	score := 0
	for _, w := range strings.FieldsFunc(folded, func(r rune) bool { return !unicode.IsLetter(r) }) {
		for _, stem := range measurableStems {
			if strings.HasPrefix(w, stem) {
				score++
				break
			}
		}
	}
	if utf8.RuneCountInString(text) >= 60 {
		score++
	}
	return score
}

// irregular English past forms and French participles that do not end in é/i/u/t/s.
var irregularPast = map[string]bool{
	"built": true, "led": true, "made": true, "wrote": true, "ran": true, "won": true, "drove": true, "taught": true,
	"grew": true, "set": true, "cut": true, "got": true, "gave": true, "took": true, "found": true, "began": true,
	"brought": true, "held": true, "kept": true, "sold": true, "spent": true, "met": true, "chose": true, "rebuilt": true,
	"put": true, "shipped": true, "sped": true, "understood": true, "overcame": true, "oversaw": true, "undertook": true,
	"conçu": true, "mis": true, "pris": true, "écrit": true, "fait": true, "construit": true, "produit": true,
	"traduit": true, "réduit": true, "introduit": true, "conduit": true, "résolu": true, "obtenu": true, "soutenu": true,
	"maintenu": true, "acquis": true, "remis": true, "permis": true, "ouvert": true, "offert": true, "découvert": true,
	"couvert": true, "atteint": true, "rejoint": true, "suivi": true, "établi": true, "réussi": true, "fourni": true,
	"défini": true, "dirigé": true,
}

// startsWithPastVerb is a heuristic: the first word is a French past participle (Développé, Conçu, Mis en place...)
// or an English past tense (Built, Designed...).
func startsWithPastVerb(s string) bool {
	s = strings.TrimLeftFunc(s, func(r rune) bool { return !unicode.IsLetter(r) })
	word := strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && r != '-' })
	if len(word) == 0 {
		return false
	}
	w := strings.ToLower(word[0])
	if irregularPast[w] {
		return true
	}
	for _, suf := range []string{"é", "ée", "és", "ées", "ed"} {
		if strings.HasSuffix(w, suf) && len([]rune(w)) > len([]rune(suf))+1 {
			return true
		}
	}
	return false
}

// chronology wants a start date on every experience and the most recent first.
func chronology(c api.ResumeContent) *api.ATSFinding {
	prev := 1 << 30
	for i, e := range c.Experience {
		k := dateKey(e.Start)
		if k == 0 {
			return &api.ATSFinding{Where: fmt.Sprintf("experience[%d].start", i), Was: e.Start}
		}
		if strings.TrimSpace(e.End) == "" {
			return &api.ATSFinding{Where: fmt.Sprintf("experience[%d].end", i), Was: e.End}
		}
		if k > prev {
			return &api.ATSFinding{Where: fmt.Sprintf("experience[%d].start", i), Was: e.Start}
		}
		prev = k
	}
	return nil
}

var monthNames = map[string]int{
	"jan": 1, "janv": 1, "janvier": 1, "january": 1, "feb": 2, "fev": 2, "fév": 2, "févr": 2, "fevrier": 2, "février": 2, "february": 2,
	"mar": 3, "mars": 3, "march": 3, "apr": 4, "avr": 4, "avril": 4, "april": 4, "may": 5, "mai": 5,
	"jun": 6, "juin": 6, "june": 6, "jul": 7, "juil": 7, "juillet": 7, "july": 7, "aug": 8, "aout": 8, "août": 8, "august": 8,
	"sep": 9, "sept": 9, "septembre": 9, "september": 9, "oct": 10, "octobre": 10, "october": 10,
	"nov": 11, "novembre": 11, "november": 11, "dec": 12, "déc": 12, "decembre": 12, "décembre": 12, "december": 12,
}

// dateKey turns "2025-06", "06/2025", "juin 2025" or "2025" into year*100+month (0 when there is no year).
func dateKey(s string) int {
	s = strings.ToLower(strings.TrimSpace(s))
	y := yearRe.FindString(s)
	if y == "" {
		return 0
	}
	year, _ := strconv.Atoi(y)
	month := 0
	rest := strings.Replace(s, y, " ", 1)
	for _, tok := range strings.FieldsFunc(rest, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if m, ok := monthNames[strings.TrimSuffix(tok, ".")]; ok {
			month = m
			break
		}
		if n, err := strconv.Atoi(tok); err == nil && n >= 1 && n <= 12 {
			month = n
			break
		}
	}
	return year*100 + month
}

func graduation(c api.ResumeContent) *api.ATSFinding {
	if len(c.Education) == 0 {
		return &api.ATSFinding{Where: "education"}
	}
	for i, e := range c.Education {
		if !yearRe.MatchString(e.End) {
			return &api.ATSFinding{Where: fmt.Sprintf("education[%d].end", i), Was: e.End}
		}
	}
	return nil
}

func ratings(c api.ResumeContent) []api.ATSFinding {
	var fs []api.ATSFinding
	for i, s := range c.Skills {
		if ratingRe.MatchString(s) {
			fs = append(fs, api.ATSFinding{Where: fmt.Sprintf("skills[%d]", i), Was: s})
		}
	}
	for i, s := range c.Languages {
		if ratingRe.MatchString(s) {
			fs = append(fs, api.ATSFinding{Where: fmt.Sprintf("languages[%d]", i), Was: s})
		}
	}
	return fs
}

// PageCount returns the pages of an uploaded file (0 for DOCX or when unknown).
func PageCount(data []byte, format string) int {
	if format != "pdf" {
		return 0
	}
	return pageCount(data)
}

// pageCount reads the number of pages of a rendered PDF (0 when unknown).
func pageCount(data []byte) (n int) {
	if len(data) == 0 {
		return 0
	}
	defer func() {
		if recover() != nil {
			n = 0
		}
	}()
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return 0
	}
	return r.NumPage()
}

// RenderForCheck renders the CV with the PDF exporter so the page and size rules see what students download.
func RenderForCheck(ctx context.Context, c api.ResumeContent, layout string, opts RenderOptions) []byte {
	out, err := NewPDFExporter().Render(ctx, c, layout, opts)
	if err != nil {
		return nil
	}
	return out
}

// sortedIDs is used by tests to check the rule list has no duplicates.
func sortedIDs() []string {
	ids := append([]string(nil), RuleIDs...)
	sort.Strings(ids)
	return ids
}
