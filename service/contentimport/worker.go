package contentimport

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"service/tracking"
)

type Worker struct {
	Store             JobStore
	Resolvers         map[Platform]DocumentResolver
	Authorize         func(context.Context, Job) error
	SaveMedia         func(context.Context, Job, int, RemoteMedia) (tracking.Asset, error)
	SaveDraft         func(context.Context, Job, Document, []tracking.Asset) (string, error)
	LeaseDuration     time.Duration
	PollInterval      time.Duration
	Now               func() time.Time
	leaseRenewTimeout time.Duration
}

const (
	workerRunTimeout        = 20 * time.Minute
	workerFinishTimeout     = 5 * time.Second
	workerLeaseRenewTimeout = 5 * time.Second
)

func (w *Worker) now() time.Time {
	if w.Now != nil {
		return w.Now().UTC()
	}
	return time.Now().UTC()
}
func (w *Worker) RunOnce(ctx context.Context) (bool, error) {
	if w.Store == nil || w.Authorize == nil || w.SaveMedia == nil || w.SaveDraft == nil || w.LeaseDuration <= 0 {
		return false, ErrUnavailable
	}
	job, err := w.Store.Claim(ctx, w.now(), w.LeaseDuration)
	if errors.Is(err, ErrNoJob) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	finish := func(status, contentID, code string) error {
		finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), workerFinishTimeout)
		defer cancel()
		return w.Store.Finish(finishCtx, job.ID, job.LeaseToken, status, contentID, code)
	}
	if err = w.Authorize(ctx, job); err != nil {
		return true, finish(Blocked, "", "permission_revoked")
	}
	doc := job.Document
	if doc == nil {
		resolver := w.Resolvers[job.Platform]
		if resolver == nil {
			return true, finish(Blocked, "", "provider_not_configured")
		}
		if err = w.Store.BeginResolve(ctx, job.ID, job.LeaseToken); err != nil {
			return true, err
		}
		resolveCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
		result, resolveErr := resolver.ResolveDocument(resolveCtx, job.URL)
		cancel()
		if resolveErr != nil {
			status, code := failureState(resolveErr)
			// Once dispatched, a transport timeout or an unusable uncertainty code
			// cannot prove rejection. Never turn these into normal retryable failures.
			var known *ResolveError
			if errors.Is(resolveErr, context.DeadlineExceeded) || errors.Is(resolveErr, context.Canceled) ||
				errors.As(resolveErr, &known) && known.Uncertain && !errorCodePattern.MatchString(known.Code) {
				status, code = Uncertain, "provider_result_unknown"
			}
			return true, finish(status, "", code)
		}
		if err = validateDocument(result); err != nil {
			status, code := failureState(err)
			return true, finish(status, "", code)
		}
		// After this point restart recovery uses the stored resolution and cannot
		// issue the paid parse request a second time.
		// A shutdown can race the response of a paid resolver. Protect only
		// the bounded checkpoint write, then stop before any further external I/O.
		saveCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), workerFinishTimeout)
		err = w.Store.SaveResolution(saveCtx, job.ID, job.LeaseToken, result)
		stop()
		if err != nil {
			return true, err
		}
		if ctx.Err() != nil {
			return true, ctx.Err()
		}
		doc = &result
	} else if err = validateDocument(*doc); err != nil {
		status, code := failureState(err)
		return true, finish(status, "", code)
	}
	// Resuming an old photo-note job must not import the watermarked web images
	// saved before the gallery resolver used the provider.
	if unverifiedGallery(job.Platform, doc.Source) {
		return true, finish(Failed, "", "xhs_gallery_incomplete")
	}
	assets := make([]tracking.Asset, 0, len(doc.Source.Media))
	for i, media := range doc.Source.Media {
		if err = w.renewLease(ctx, job); err != nil {
			return true, err
		}
		if err = w.Authorize(ctx, job); err != nil {
			return true, finish(Blocked, "", "permission_revoked")
		}
		asset, saveErr := w.saveMediaWithLeaseRenewal(ctx, job, i, media)
		if saveErr != nil {
			status, code := failureState(saveErr)
			return true, finish(status, "", code)
		}
		if asset.ID == "" || asset.Kind != media.Kind {
			return true, finish(Failed, "", "invalid_stored_media")
		}
		assets = append(assets, asset)
	}
	if err = w.renewLease(ctx, job); err != nil {
		return true, err
	}
	if err = w.Authorize(ctx, job); err != nil {
		return true, finish(Blocked, "", "permission_revoked")
	}
	contentID, err := w.SaveDraft(ctx, job, *doc, assets)
	if err != nil {
		status, code := failureState(err)
		return true, finish(status, "", code)
	}
	if contentID == "" {
		return true, finish(Failed, "", "draft_save_failed")
	}
	return true, finish(Ready, contentID, "")
}

func (w *Worker) renewLease(ctx context.Context, job Job) error {
	timeout := w.leaseRenewTimeout
	if timeout <= 0 {
		timeout = workerLeaseRenewTimeout
	}
	renewCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return w.Store.Renew(renewCtx, job.ID, job.LeaseToken, w.now(), w.LeaseDuration)
}

func (w *Worker) saveMediaWithLeaseRenewal(ctx context.Context, job Job, index int, media RemoteMedia) (tracking.Asset, error) {
	operationCtx, cancel := context.WithCancel(ctx)
	stop := make(chan struct{})
	heartbeatDone := make(chan error, 1)
	interval := w.LeaseDuration / 3
	if interval <= 0 {
		interval = time.Second
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				heartbeatDone <- nil
				return
			case <-operationCtx.Done():
				heartbeatDone <- nil
				return
			case <-ticker.C:
				if err := w.renewLease(operationCtx, job); err != nil {
					heartbeatDone <- err
					cancel()
					return
				}
			}
		}
	}()
	asset, saveErr := w.SaveMedia(operationCtx, job, index, media)
	close(stop)
	heartbeatErr := <-heartbeatDone
	cancel()
	if heartbeatErr != nil {
		return tracking.Asset{}, heartbeatErr
	}
	return asset, saveErr
}

func (w *Worker) Run(ctx context.Context) {
	poll := w.PollInterval
	if poll <= 0 {
		poll = 2 * time.Second
	}
	for ctx.Err() == nil {
		jobCtx, cancel := context.WithTimeout(ctx, workerRunTimeout)
		worked, err := w.RunOnce(jobCtx)
		cancel()
		delay := poll
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			log.Printf("[content-import] error worker=import error_type=%T", err)
			delay = 10 * time.Second
		} else if worked {
			delay = 30 * time.Second
		}
		// A single lane and spacing apply across platforms, including after a failed
		// parse. Do not rotate cookies or repeatedly hit a verification page.
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
func failureState(err error) (string, string) {
	var contentError *tracking.Error
	if errors.As(err, &contentError) {
		if contentError.Status == 401 || contentError.Status == 403 {
			return Blocked, "permission_revoked"
		}
		if contentError.Status >= 400 && contentError.Status < 500 {
			return Failed, "invalid_draft"
		}
	}
	var known *ResolveError
	if errors.As(err, &known) {
		code := known.Code
		if code == "" || len(code) > 64 {
			return Failed, "import_failed"
		}
		for _, c := range code {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
				return Failed, "import_failed"
			}
		}
		if known.Uncertain {
			return Uncertain, code
		}
		switch code {
		case "disabled", "provider_not_configured", "browser_required", "requires_login", "verification_required", "rate_limited", "unsupported_encryption", "unsupported_embed", "unsupported_video", "risk_control", "media_source_expired", "private_storage_required", "xhs_unknown_source", "invalid_xhs_response":
			return Blocked, code
		}
		return Failed, code
	}
	return Failed, "import_failed"
}
func unverifiedGallery(platform Platform, source Source) bool {
	return platform == Xiaohongshu && len(source.Media) > 0 && source.Media[0].Kind == "image" && !source.WatermarkExtraction
}

func validateDocument(doc Document) error {
	if (doc.Source.Title == "" && doc.Source.Platform != Douyin) || doc.Body.Schema != 1 || len(doc.Body.Blocks) == 0 || len(doc.Body.Blocks) > 500 || len(doc.Source.Media) > 50 {
		return fail("invalid_document")
	}
	if len(doc.Warnings) > 0 {
		return fail("unsupported_embed")
	}
	refs := map[string]string{}
	for i, m := range doc.Source.Media {
		if m.Kind != "image" && m.Kind != "video" {
			return fail("invalid_media")
		}
		if m.URL == "" {
			if m.Kind == "video" {
				return fail("missing_video")
			}
			return fail("missing_media")
		}
		refs[fmt.Sprintf("remote-%04d", i)] = m.Kind
	}
	for _, block := range doc.Body.Blocks {
		if block.Kind == "image" || block.Kind == "video" {
			if refs[block.MediaID] != block.Kind {
				return fail("missing_media")
			}
		}
	}
	return nil
}

// VideoDocumentResolver only normalizes provider data. Storage and draft writes
// remain in Worker so no temporary CDN link can masquerade as an imported file.
type VideoDocumentResolver struct{ Resolver Resolver }

func (v VideoDocumentResolver) ResolveDocument(ctx context.Context, link string) (Document, error) {
	if v.Resolver == nil {
		return Document{}, fail("provider_not_configured")
	}
	source, err := v.Resolver.Resolve(ctx, link)
	if err != nil {
		return Document{}, err
	}
	doc := Document{Source: source, Body: tracking.ArticleDocument{Schema: 1}}
	for _, text := range strings.Split(strings.ReplaceAll(source.Text, "\r\n", "\n"), "\n") {
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		if len(text) > 10000 {
			return Document{}, fail("article_too_large")
		}
		doc.Body.Blocks = append(doc.Body.Blocks, tracking.ArticleBlock{Kind: "paragraph", Text: text})
	}
	for i, m := range source.Media {
		doc.Body.Blocks = append(doc.Body.Blocks, tracking.ArticleBlock{Kind: m.Kind, MediaID: fmt.Sprintf("remote-%04d", i), Caption: m.Caption})
	}
	if source.CoverURL != "" {
		for i, media := range doc.Source.Media {
			if media.Kind == "image" && media.URL == source.CoverURL {
				doc.CoverRef = fmt.Sprintf("remote-%04d", i)
				break
			}
		}
		if doc.CoverRef == "" {
			index := len(doc.Source.Media)
			doc.Source.Media = append(doc.Source.Media, RemoteMedia{ID: source.ID + "-cover", Kind: "image", URL: source.CoverURL})
			doc.CoverRef = fmt.Sprintf("remote-%04d", index)
		}
	}
	return doc, validateDocument(doc)
}
