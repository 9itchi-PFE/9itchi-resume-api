package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"9itchi-resume-api/core"
	"9itchi-resume-api/models/api"
	"9itchi-resume-api/models/db"
	"9itchi-resume-api/utils"

	"go.uber.org/zap"
)

// parseTimeout bounds the background reading of one uploaded CV, retry included.
const parseTimeout = 4 * time.Minute

// parseRetryWait is the pause before the one retry of a parse that failed because ai-api was busy
// (rate-limited providers, 5xx, network). A var so tests skip the wait.
var parseRetryWait = 20 * time.Second

// parseRetryMin is the time a retry needs left before parseTimeout (one failed parse took ~75 s in production).
const parseRetryMin = 90 * time.Second

// readUpload extracts the text of an uploaded CV, asks ai-api to structure it and stores the result,
// unless the user edited the CV meanwhile (ApplyParsed only writes while the status is still pending).
// It runs in the background with its own context; failures only flip parse_status to failed, with the reason in
// parse_error. A PDF whose text is empty, garbled or not taken for a CV is read as pages by a vision model instead.
func (s *resumeService) readUpload(resumeID, format string, data []byte) {
	ctx, cancel := context.WithTimeout(context.Background(), parseTimeout)
	defer cancel()
	started := time.Now()
	fail := func(step, reason string, err error) {
		utils.Logger.Warn("cv reading failed", zap.String("step", step), zap.String("reason", reason), zap.String("resume_id", resumeID), zap.Error(err))
		if err := s.repo.SetParseFailed(ctx, resumeID, reason); err != nil {
			utils.Logger.Error("cv reading: mark failed", zap.Error(err))
		}
	}
	var parsed *core.ParsedResume
	var err error
	var text string
	via, mediaType := "text", ""
	switch format {
	case "jpeg", "png":
		// A photo of a CV has no text layer: ai-api reads the picture itself.
		via, mediaType = "image", "image/"+format
	default:
		if text, err = core.ExtractText(format, data); err == nil && core.LooksGarbled(text) {
			err = core.ErrGarbledText
		}
		if err != nil && format != "pdf" {
			fail("extract", extractReason(err), err)
			return
		}
	}
	// firstReason is why the text could not be used when the pages were read instead.
	firstReason := ""
	readPages := func(why error, reason string) {
		utils.Logger.Info("cv reading: text unusable, reading the PDF pages", zap.String("resume_id", resumeID), zap.Error(why))
		firstReason, text, via, mediaType = reason, "", "pdf_pages", "application/pdf"
	}
	if err != nil {
		readPages(err, extractReason(err))
	}
	parsed, err = s.parseWithRetry(ctx, resumeID, func() (*core.ParsedResume, error) {
		if mediaType != "" {
			return s.parser.ParseImage(ctx, mediaType, data)
		}
		return s.parser.Parse(ctx, text)
	})
	if errors.Is(err, core.ErrNoCVContent) && format == "pdf" && mediaType == "" {
		// The text read fine but ai-api found no CV in it: a font mapped to the wrong letters looks like this too.
		readPages(err, parseReason(err))
		parsed, err = s.parseWithRetry(ctx, resumeID, func() (*core.ParsedResume, error) {
			return s.parser.ParseImage(ctx, mediaType, data)
		})
	}
	if err != nil {
		reason := parseReason(err)
		if firstReason != "" {
			reason = firstReason + ">" + reason
		}
		fail("parse", reason, err)
		return
	}
	content := withDefaultStyle(parsed.Content)
	if len(content.SectionOrderKeys) == 0 {
		content.SectionOrderKeys = core.InferSectionOrder(text, content)
	}
	var photo []byte
	if format != "jpeg" && format != "png" {
		photo = core.ExtractPhoto(format, data)
	}
	if photo == nil && content.Style.ShowPhoto == nil {
		// The uploaded CV shows no photo: keep it that way instead of an initials placeholder.
		hide := false
		content.Style.ShowPhoto = &hide
	}
	raw, apiErr := encodeContent(content)
	if apiErr != nil {
		fail("encode", "encode_failed", apiErr.Error)
		return
	}
	lang := parsed.Language
	if lang != "fr" && lang != "en" && lang != "ar" {
		lang = ""
	}
	removed := []string{}
	for _, r := range parsed.Removed {
		switch r {
		case "age", "birth_date", "nationality", "marital_status", "full_address":
			removed = append(removed, r)
		}
	}
	report, _ := json.Marshal(api.ParseReport{
		Pages:     core.PageCount(data, format),
		Seconds:   int(time.Since(started).Round(time.Second) / time.Second),
		Rewritten: max(parsed.Rewritten, 0),
		Removed:   removed,
		Via:       via,
	})
	applied, err := s.repo.ApplyParsed(ctx, resumeID, raw, lang, report)
	if err != nil {
		fail("store", "store_failed", err)
		return
	}
	if !applied {
		utils.Logger.Info("cv reading discarded: edited meanwhile", zap.String("resume_id", resumeID))
		return
	}
	s.importPhoto(ctx, resumeID, photo)
}

// importPhoto keeps the picture embedded in the uploaded CV as the CV photo, unless the user already set one.
func (s *resumeService) importPhoto(ctx context.Context, resumeID string, photo []byte) {
	if photo == nil {
		return
	}
	if has, err := s.files.HasPhoto(ctx, resumeID); err != nil || has {
		return
	}
	sum := sha256.Sum256(photo)
	if _, err := s.files.Create(ctx, &db.ResumeFile{
		ResumeID: resumeID, Kind: "photo", Format: "jpeg", Filename: "photo.jpeg", ContentType: "image/jpeg",
		SizeBytes: int64(len(photo)), SHA256: hex.EncodeToString(sum[:]), Data: photo,
	}); err != nil {
		utils.Logger.Warn("cv reading: store photo", zap.String("resume_id", resumeID), zap.Error(err))
	}
}

// parseWithRetry runs one reading; when ai-api is busy (429, 5xx, network) it waits and runs it once more, as long as
// the budget left allows.
func (s *resumeService) parseWithRetry(ctx context.Context, resumeID string, read func() (*core.ParsedResume, error)) (*core.ParsedResume, error) {
	parsed, err := read()
	if errors.Is(err, core.ErrPeerUnavailable) {
		if deadline, _ := ctx.Deadline(); time.Until(deadline) > parseRetryWait+parseRetryMin {
			utils.Logger.Info("cv reading: ai busy, retrying", zap.String("resume_id", resumeID), zap.Error(err))
			select {
			case <-time.After(parseRetryWait):
				parsed, err = read()
			case <-ctx.Done():
			}
		}
	}
	return parsed, err
}

// extractReason is the parse_error code of a text extraction that failed or gave unusable text.
func extractReason(err error) string {
	switch {
	case errors.Is(err, core.ErrNoText):
		return "extract_no_text"
	case errors.Is(err, core.ErrUnreadable):
		return "extract_unreadable"
	case errors.Is(err, core.ErrGarbledText):
		return "text_garbled"
	}
	return "extract_failed"
}

// parseReason is the parse_error code of a reading ai-api refused or could not do.
func parseReason(err error) string {
	switch {
	case errors.Is(err, core.ErrNoCVContent):
		return "ai_no_cv_content"
	case errors.Is(err, core.ErrPeerUnavailable):
		return "ai_unavailable"
	}
	return "ai_rejected"
}
