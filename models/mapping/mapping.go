package mapping

import (
	"encoding/json"
	"regexp"

	"9itchi-resume-api/models/api"
	"9itchi-resume-api/models/db"
)

// NormalizeContent replaces nil slices by empty ones so JSON output has [] instead of null.
func NormalizeContent(c api.ResumeContent) api.ResumeContent {
	if c.Contact.Links == nil {
		c.Contact.Links = []string{}
	}
	if c.Experience == nil {
		c.Experience = []api.Experience{}
	}
	for i := range c.Experience {
		if c.Experience[i].Description == nil {
			c.Experience[i].Description = []string{}
		}
	}
	if c.Education == nil {
		c.Education = []api.Education{}
	}
	if c.Skills == nil {
		c.Skills = []string{}
	}
	if c.Languages == nil {
		c.Languages = []string{}
	}
	if c.Certifications == nil {
		c.Certifications = []api.Certification{}
	}
	return c
}

// ParseContent decodes stored jsonb into the typed schema. Empty or invalid JSON yields an empty document.
func ParseContent(raw []byte) api.ResumeContent {
	var c api.ResumeContent
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &c)
	}
	c = NormalizeContent(c)
	for i := range c.Experience {
		c.Experience[i].Description = dropBulletMarks(c.Experience[i].Description)
	}
	for i := range c.Projects {
		c.Projects[i].Description = dropBulletMarks(c.Projects[i].Description)
	}
	for i := range c.Extra {
		for j := range c.Extra[i].Entries {
			c.Extra[i].Entries[j].Description = dropBulletMarks(c.Extra[i].Entries[j].Description)
		}
	}
	return c
}

// bulletMark is a list marker an imported CV left at the start of a line ("- Conçu", "• Built"): every template and
// the web preview draw their own, so it showed twice. A dash or star counts only when a space follows, so "-30 %"
// stays.
var bulletMark = regexp.MustCompile(`^\s*(?:[•·▪●◦‣■□►▶➢➤✓✔]\s*|[-–—*](?:\s+|$))+`)

// gluedMark is a dash read from a PDF without its space ("-Développé", a 9itchi export): a letter follows, never a figure.
var gluedMark = regexp.MustCompile(`^[-–—*](\p{L})`)

func dropBulletMarks(lines []string) []string {
	for i, l := range lines {
		lines[i] = gluedMark.ReplaceAllString(bulletMark.ReplaceAllString(l, ""), "$1")
	}
	return lines
}

func ResumeToResponse(r *db.Resume) api.ResumeResponse {
	return api.ResumeResponse{
		ID:          r.ID,
		Title:       r.Title,
		TemplateID:  r.TemplateID,
		Version:     r.Version,
		ParseStatus: r.ParseStatus,
		Language:    r.Language,
		ParseError:  deref(r.ParseError),
		ParseReport: ParseReport(r.ParseReport),
		Content:     ParseContent(r.Content),
		CreatedAt:   r.CreatedAt,
		UpdatedAt:   r.UpdatedAt,
	}
}

func ResumeSummaryToItem(r db.ResumeSummary) api.ResumeListItem {
	return api.ResumeListItem{
		ID:         r.ID,
		Title:      r.Title,
		TemplateID: r.TemplateID,
		Version:    r.Version,
		CreatedAt:  r.CreatedAt,
		UpdatedAt:  r.UpdatedAt,
	}
}

func VersionToResponse(v db.ResumeVersionMeta) api.VersionResponse {
	return api.VersionResponse{ID: v.ID, VersionNo: v.VersionNo, Label: v.Label, CreatedAt: v.CreatedAt}
}

func TemplateToResponse(t *db.Template) api.TemplateResponse {
	return api.TemplateResponse{
		ID:         t.ID,
		Name:       t.Name,
		Layout:     t.Layout,
		PreviewURL: t.PreviewURL,
		Active:     t.Active,
		CreatedAt:  t.CreatedAt,
		UpdatedAt:  t.UpdatedAt,
	}
}

func FileMetaToResponse(f *db.ResumeFileMeta) api.FileResponse {
	return api.FileResponse{
		ID:          f.ID,
		ResumeID:    f.ResumeID,
		Kind:        f.Kind,
		Format:      f.Format,
		Filename:    f.Filename,
		ContentType: f.ContentType,
		SizeBytes:   f.SizeBytes,
		SHA256:      f.SHA256,
		CreatedAt:   f.CreatedAt,
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ParseReport decodes resumes.parse_report (nil when absent or invalid).
func ParseReport(raw []byte) *api.ParseReport {
	if len(raw) == 0 {
		return nil
	}
	var rep api.ParseReport
	if json.Unmarshal(raw, &rep) != nil {
		return nil
	}
	if rep.Removed == nil {
		rep.Removed = []string{}
	}
	return &rep
}
