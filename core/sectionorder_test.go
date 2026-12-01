package core

import (
	"testing"

	"9itchi-resume-api/models/api"

	"github.com/stretchr/testify/assert"
)

func TestInferSectionOrder(t *testing.T) {
	text := "Ines Mansour\nPROFILE\nEngineer with skills in Go.\nPROFESSIONAL EXPERIENCE\nIngenico 07/2024\n" +
		"PROJECTS\nCoachify\nFormation\nENIS 2024\nCERTIFICATIONS AND PUBLICATIONS\nAZ-900\nSKILLS\nGo\nAwards\n1st\n" +
		"Extracurricular activities\nNASA\nLANGUAGES\nEnglish\nSKILLS\n"
	c := api.ResumeContent{Extra: []api.ExtraSection{{Title: "Extracurricular Activities"}, {Title: "Awards"}, {Title: "Publications"}}}
	assert.Equal(t, []string{"summary", "experience", "projects", "education", "certifications", "skills", "extra:1", "extra:0", "languages"},
		InferSectionOrder(text, c))
}

func TestInferSectionOrderArabicAndFrench(t *testing.T) {
	assert.Equal(t, []string{"skills", "education"}, InferSectionOrder("المهارات\nGo\nÉtudes\nENIS", api.ResumeContent{}))
	assert.Equal(t, []string{"experience", "languages"}, InferSectionOrder("Expériences professionnelles :\nLangues", api.ResumeContent{}))
}

func TestInferSectionOrderNeedsTwoHeadings(t *testing.T) {
	assert.Nil(t, InferSectionOrder("Ines\nSKILLS\nGo", api.ResumeContent{}))
	// Long lines, dates and e-mails are content, not headings.
	assert.Nil(t, InferSectionOrder("I gained experience with many skills over the years\nEducation 2021\nskills@x.tn", api.ResumeContent{}))
}

func TestInferSectionOrderMatchesWholeWords(t *testing.T) {
	// "Informations" is not "formation", a stage is experience, programming languages are skills.
	text := "Informations personnelles\nStage de fin d'études\nSiemens\nFormations\nENIT\nLangages de programmation\nGo\nLangues\nArabe"
	assert.Equal(t, []string{"experience", "education", "skills", "languages"}, InferSectionOrder(text, api.ResumeContent{}))
	assert.Equal(t, []string{"experience", "projects"}, InferSectionOrder("Stages et projets\nX\nProjets académiques", api.ResumeContent{}))
}

func TestInferSectionOrderSkipsContentLines(t *testing.T) {
	// A job title above the headings, an entry title and sentence-like lines do not place a section.
	text := "Project Manager\nlinkedin.com/in/ines\nEXPÉRIENCE\nSummer Internship\nwork on projects\nI did skills.\nPROJETS\nCoachify\nCOMPÉTENCES\nGo"
	assert.Equal(t, []string{"experience", "projects", "skills"}, InferSectionOrder(text, api.ResumeContent{}))
}

func TestInferSectionOrderJoinsLetterSpacedHeadings(t *testing.T) {
	text := "F O R M A T I O N\nENIS\nE X P É R I E N C E  P R O F E S S I O N N E L L E\nVermeg"
	assert.Equal(t, []string{"education", "experience"}, InferSectionOrder(text, api.ResumeContent{}))
}

func TestInferSectionOrderPutsUntitledSummaryFirst(t *testing.T) {
	c := api.ResumeContent{Summary: "Étudiante en génie logiciel."}
	assert.Equal(t, []string{"summary", "experience", "education"}, InferSectionOrder("Ines\nExpérience\nX\nÉducation\nY", c))
}
