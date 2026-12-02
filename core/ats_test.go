package core

import (
	"context"
	"strings"
	"testing"

	"9itchi-resume-api/models/api"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func goodCV() api.ResumeContent {
	return api.ResumeContent{
		Contact: api.Contact{Name: "Ines Mansour", Email: "ines@example.tn", Phone: "+216 20 000 000", Location: "Sfax, Tunisie",
			Links: []string{"https://linkedin.com/in/ines", "https://github.com/ines"}},
		Summary: "Élève ingénieure en génie logiciel, passionnée par les systèmes embarqués. Projet de semestre : un lecteur NFC qui synchronise 300 badges hors ligne.",
		Experience: []api.Experience{
			{Company: "Sfax Digital", Title: "Stagiaire", Start: "juin 2025", End: "août 2025", Description: []string{
				"Développé en React la page de réservation d'une clinique, utilisée pour 400 rendez-vous par mois.",
				"Réduit de 30 % le temps de chargement avec une équipe de quatre.",
			}},
			{Company: "ENIS", Title: "Projet", Start: "2024-09", End: "2025-01", Description: []string{
				"Conçu un lecteur de badges NFC en C++ synchronisant 15 terminaux.",
			}},
		},
		Education:      []api.Education{{School: "ENIS", Degree: "Génie logiciel", Start: "2022", End: "2027"}},
		Skills:         []string{"C++", "React", "Linux", "Go"},
		Languages:      []string{"Français : courant", "Anglais : B2 (TOEIC 850)"},
		Certifications: []api.Certification{{Name: "Google Data Analytics", Issuer: "Coursera", Year: "2025"}},
	}
}

func check(c api.ResumeContent, mod ...func(*ATSInput)) map[string]api.ATSRuleResult {
	in := ATSInput{Content: c, Language: "fr", ExportFilename: "ines_mansour.pdf",
		Rendered: RenderForCheck(context.Background(), c, "classic", RenderOptions{Language: "fr"})}
	for _, m := range mod {
		m(&in)
	}
	out := CheckATS(in)
	byID := map[string]api.ATSRuleResult{}
	for _, r := range out.Rules {
		byID[r.ID] = r
	}
	return byID
}

func TestRuleList(t *testing.T) {
	assert.Len(t, RuleIDs, 24)
	ids := sortedIDs()
	for i := 1; i < len(ids); i++ {
		assert.NotEqual(t, ids[i-1], ids[i], "duplicate rule id")
	}
	for _, id := range RuleIDs {
		assert.NotEmpty(t, ruleGroups[id], id)
	}
}

func TestGoodCVPassesEverything(t *testing.T) {
	c := goodCV()
	out := CheckATS(ATSInput{Content: c, Language: "fr", ExportFilename: "ines_mansour.pdf", Rendered: RenderForCheck(context.Background(), c, "classic", RenderOptions{Language: "fr"})})
	for _, r := range out.Rules {
		assert.NotEqual(t, RuleFix, r.Status, "%s: %+v", r.ID, r.ATSFinding)
	}
	assert.Equal(t, 24, out.Passed)
	assert.Equal(t, 0, out.ToFix)
	assert.Equal(t, "ines_mansour.pdf", findRule(out, "file_name").Now)
}

func findRule(out api.ATSCheckResponse, id string) api.ATSRuleResult {
	for _, r := range out.Rules {
		if r.ID == id {
			return r
		}
	}
	return api.ATSRuleResult{}
}

func TestEachRuleCanFail(t *testing.T) {
	cases := []struct {
		id    string
		mod   func(c *api.ResumeContent)
		where string
	}{
		{"contact_details", func(c *api.ResumeContent) { c.Contact.Phone = "" }, "contact.phone"},
		{"no_personal_details", func(c *api.ResumeContent) {
			c.Summary = "Étudiante de 23 ans, célibataire, passionnée par le développement web et les systèmes embarqués, curieuse."
		}, "summary"},
		{"profile_links", func(c *api.ResumeContent) { c.Contact.Links = nil }, "contact.links"},
		{"summary", func(c *api.ResumeContent) { c.Summary = "Étudiante." }, "summary"},
		{"action_verbs", func(c *api.ResumeContent) {
			c.Experience[0].Description[1] = "Fonctionne sans réseau et synchronise 20 badges."
		}, "experience[0].description[1]"},
		{"quantified_results", func(c *api.ResumeContent) {
			c.Experience[0].Description = []string{"Développé la page de réservation.", "Réduit le temps de chargement."}
			c.Experience[1].Description = []string{"Conçu un lecteur de badges NFC."}
		}, "experience[0].description[1]"}, // the line a figure suits most ("Réduit le temps") comes first
		{"short_bullets", func(c *api.ResumeContent) {
			c.Experience[1].Description[0] = "Conçu " + strings.Repeat("un lecteur, ", 30) + "15 fois."
		}, "experience[1].description[0]"},
		{"no_first_person", func(c *api.ResumeContent) {
			c.Experience[0].Description[0] = "Développé avec mon équipe 3 modules React."
		}, "experience[0].description[0]"},
		{"number_style", func(c *api.ResumeContent) {
			c.Experience[0].Description[1] = "Réduit le temps de chargement avec 4 développeurs, 30 % de gain."
		}, "experience[0].description[1]"},
		{"reverse_chronological", func(c *api.ResumeContent) { c.Experience[0], c.Experience[1] = c.Experience[1], c.Experience[0] }, "experience[1].start"},
		{"graduation_year", func(c *api.ResumeContent) { c.Education[0].End = "" }, "education[0].end"},
		{"no_skill_ratings", func(c *api.ResumeContent) { c.Languages = []string{"Anglais ★★★★☆"} }, "languages[0]"},
		{"relevant_skills", func(c *api.ResumeContent) { c.Skills = nil }, "skills"},
		{"certifications", func(c *api.ResumeContent) { c.Certifications = nil }, "certifications"},
	}
	for _, tc := range cases {
		c := goodCV()
		tc.mod(&c)
		r := check(c)[tc.id]
		assert.Equal(t, RuleFix, r.Status, tc.id)
		assert.Equal(t, tc.where, r.Where, tc.id)
	}
}

func TestPageSizeFileAndLanguageRules(t *testing.T) {
	c := goodCV()
	for i := 0; i < 12; i++ {
		c.Experience = append(c.Experience, api.Experience{Company: "X", Start: "2020", End: "2021",
			Description: []string{"Développé 3 modules.", "Développé 4 écrans.", "Développé 5 services."}})
	}
	r := check(c)
	assert.Equal(t, RuleFix, r["one_page"].Status)
	assert.Equal(t, RuleOK, r["pdf_size"].Status)

	r = check(goodCV(), func(in *ATSInput) { in.ExportFilename = "" })
	assert.Equal(t, RuleFix, r["file_name"].Status)
	assert.Equal(t, "contact.name", r["file_name"].Where)

	r = check(goodCV(), func(in *ATSInput) { in.TargetLanguage = "en" })
	assert.Equal(t, RuleFix, r["company_language"].Status)
	assert.Equal(t, "en", r["company_language"].Now)
	r = check(goodCV(), func(in *ATSInput) { in.TargetLanguage = "fr" })
	assert.Equal(t, RuleOK, r["company_language"].Status)
	r = check(goodCV())
	assert.Equal(t, RuleTip, r["company_language"].Status, "no target language: a tip")
}

func TestStartsWithPastVerb(t *testing.T) {
	for _, s := range []string{"Développé une API", "Conçu un lecteur", "Mis en place la CI", "Réalisé", "Built a parser", "Designed", "Led a team", "• Optimisé les requêtes"} {
		assert.True(t, startsWithPastVerb(s), s)
	}
	for _, s := range []string{"Fonctionne sans réseau", "Développement d'une API", "Responsable de", "I built", "Ed tech", "Développe une API"} {
		assert.False(t, startsWithPastVerb(s), s)
	}
}

func TestNumberStyle(t *testing.T) {
	for _, s := range []string{"Encadré 4 stagiaires", "Testé quinze anomalies", "Fixed twelve bugs", "reaching ninety-nine percent", "Led 3 developers in 2 sec"} {
		assert.True(t, badNumberStyle(s), s)
	}
	for _, s := range []string{"Encadré quatre stagiaires", "Corrigé 15 anomalies", "Réduit de 3 % le temps", "Migré vers Java 17", "Livré la v2",
		"Reduced UPP plugin latency from 2 sec to under 100 ms", "Stage de 6 mois", "5 years of Go"} {
		assert.False(t, badNumberStyle(s), s)
	}
}

func TestDateKey(t *testing.T) {
	assert.Equal(t, 202506, dateKey("2025-06"))
	assert.Equal(t, 202506, dateKey("06/2025"))
	assert.Equal(t, 202506, dateKey("juin 2025"))
	assert.Equal(t, 202509, dateKey("Sept. 2025"))
	assert.Equal(t, 202500, dateKey("2025"))
	assert.Equal(t, 0, dateKey("aujourd'hui"))
}

func TestPageCount(t *testing.T) {
	assert.Equal(t, 0, pageCount(nil))
	assert.Equal(t, 0, pageCount([]byte("%PDF-garbage")))
	out := RenderForCheck(context.Background(), goodCV(), "modern", RenderOptions{Language: "en"})
	require.NotEmpty(t, out)
	assert.Equal(t, 1, pageCount(out))
}

func TestProjectsAndSkillGroupsAreChecked(t *testing.T) {
	c := goodCV()
	c.Projects = []api.Project{{Name: "Marketplace", Description: []string{"Plateforme d'achat-vente entre 300 étudiants."}}}
	out := CheckATS(ATSInput{Content: c, Language: "fr", ExportFilename: "ines_mansour.pdf"})
	assert.Equal(t, "projects[0].description[0]", findRule(out, "action_verbs").Where, "project lines must start with a past verb too")

	c = goodCV()
	c.SkillGroups = []api.SkillGroup{{Label: "Langages", Items: c.Skills}}
	c.Skills = nil
	out = CheckATS(ATSInput{Content: c, Language: "fr", ExportFilename: "ines_mansour.pdf"})
	assert.Equal(t, RuleOK, findRule(out, "relevant_skills").Status, "grouped skills count")
}

func TestEveryOffendingLineIsListed(t *testing.T) {
	c := goodCV()
	long := strings.Repeat("a", MaxBulletRunes+1)
	c.Experience[0].Description = []string{"Développé " + long, "", "Conçu une API.", "Mis en place " + long}
	out := CheckATS(ATSInput{Content: c, Language: "fr", ExportFilename: "ines_mansour.pdf"})
	r := findRule(out, "short_bullets")
	require.Equal(t, RuleFix, r.Status)
	assert.Equal(t, "experience[0].description[0]", r.Where, "the first line stays in where")
	require.Len(t, r.Findings, 2)
	assert.Equal(t, "experience[0].description[3]", r.Findings[1].Where)

	assert.Empty(t, findRule(out, "contact_details").Findings, "rules that do not look at lines list nothing")

	// Half the lines need a figure: with 1 of 5, 2 more are needed and the 4 without are listed.
	c = goodCV()
	c.Experience[0].Description = []string{"Conçu une API.", "Conçu un site.", "Conçu un outil.", "Conçu un module.", "Réduit de 30 % les arrêts."}
	c.Experience, c.Projects = c.Experience[:1], nil
	q := findRule(CheckATS(ATSInput{Content: c, Language: "fr", ExportFilename: "ines_mansour.pdf"}), "quantified_results")
	require.Equal(t, RuleFix, q.Status)
	assert.Len(t, q.Findings, 4)
	assert.Equal(t, 2, q.Need)
	assert.Empty(t, findRule(out, "action_verbs").Findings, "a rule that passes lists nothing")

	// Only need lines must get a figure: the ones a figure suits come first, the others keep the CV's order.
	c.Experience[0].Description = []string{"Conçu une API.", "Participé aux réunions d'équipe.", "Automatisé le déploiement des serveurs de test avec Ansible.",
		"Rédigé la documentation.", "Optimisé les requêtes SQL du module de facturation.", "Réduit de 30 % les arrêts."}
	q = findRule(CheckATS(ATSInput{Content: c, Language: "fr", ExportFilename: "ines_mansour.pdf"}), "quantified_results")
	require.Len(t, q.Findings, 5)
	assert.Equal(t, 2, q.Need)
	var order []string
	for _, f := range q.Findings {
		order = append(order, f.Was)
	}
	assert.Equal(t, []string{"Automatisé le déploiement des serveurs de test avec Ansible.", "Optimisé les requêtes SQL du module de facturation.",
		"Conçu une API.", "Participé aux réunions d'équipe.", "Rédigé la documentation."}, order)
}

func TestLockGroups(t *testing.T) {
	res := api.ATSCheckResponse{Passed: 1, Total: 3, ToFix: 2, Rules: []api.ATSRuleResult{
		{ID: "summary", Group: "summary", Status: RuleOK},
		{ID: "action_verbs", Group: "experience", Status: RuleFix, ATSFinding: api.ATSFinding{Where: "experience[0].description[0]", Was: "Responsable de…"}},
		{ID: "one_page", Group: "layout", Status: RuleFix},
	}}
	q := &Quotas{Limits: map[string]int{"ats_experience": 0, "ats_layout": 2, "ats_unknown": 0}}
	out := LockGroups(res, q.Shows)
	assert.Equal(t, []string{"experience"}, out.LockedGroups)
	assert.Equal(t, api.ATSRuleResult{ID: "action_verbs", Group: "experience", Status: RuleLocked}, out.Rules[1])
	assert.Equal(t, res.Rules[0], out.Rules[0])
	assert.Equal(t, res.Rules[2], out.Rules[2], "a key above 0 shows the group")
	assert.Equal(t, 2, out.ToFix, "the totals stay those of the whole CV")
	assert.Equal(t, "Responsable de…", res.Rules[1].Was, "the full result is left as it was")

	var none *Quotas
	open := LockGroups(res, none.Shows)
	assert.Equal(t, []string{}, open.LockedGroups)
	assert.Equal(t, res.Rules, open.Rules)
	assert.True(t, (&Quotas{Limits: map[string]int{}}).Shows("layout"), "no key: shown")
	for _, g := range ruleGroups {
		assert.Contains(t, ATSGroups, g)
	}
}
