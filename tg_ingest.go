package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"time"

	gotd "github.com/gotd/td/tg"
)

// VACANCY INGESTION PIPELINE
// ============================================================================
type Post struct {
	ID        string    `json:"id"`
	ChannelID int64     `json:"channel_id"`
	Channel   string    `json:"channel"`
	Category  string    `json:"category"`
	MessageID int64     `json:"message_id"`
	Text      string    `json:"text"`
	Date      time.Time `json:"date"`
	URL       string    `json:"url"`
}

// FetchPosts connects to Telegram via MTProto and fetches posts newer than watermarks.
func (c *TGClient) FetchPosts(ctx context.Context, limitPerChannel int, wm Watermarks, channelIDs []int64) ([]Post, map[int64]int64, error) {
	if limitPerChannel <= 0 {
		limitPerChannel = 50
	}

	if c.SessionPath == "" {
		return nil, nil, errors.New("cannot fetch telegram posts: session path not configured")
	}

	var (
		watermarks map[int64]int64
		err        error
	)

	if wm != nil {
		watermarks, err = wm.LastMessageIDs(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("load channel watermarks: %w", err)
		}
	}

	client, err := c.newTelegramClient(ctx)
	if err != nil {
		return nil, nil, err
	}

	var posts []Post
	cursors := make(map[int64]int64)

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	err = client.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		api := client.API()

		dialogs, err := invokeRPC(ctx, DefaultRPCTimeout, func(rpcCtx context.Context) (gotd.MessagesDialogsClass, error) {
			return api.MessagesGetDialogs(rpcCtx, &gotd.MessagesGetDialogsRequest{
				OffsetPeer: &gotd.InputPeerEmpty{},
				Limit:      100,
			})
		})
		if err != nil {
			return fmt.Errorf("load telegram dialogs: %w", err)
		}

		type targetChannel struct {
			ID         int64
			AccessHash int64
			Title      string
			Username   string
			Category   string
		}

		var targets []targetChannel
		seenChannels := make(map[int64]bool)

		var chats []gotd.ChatClass
		switch d := dialogs.(type) {
		case *gotd.MessagesDialogs:
			chats = d.Chats
		case *gotd.MessagesDialogsSlice:
			chats = d.Chats
		}

		channelSet := make(map[int64]bool, len(channelIDs))
		for _, id := range channelIDs {
			channelSet[id] = true
		}

		for _, chat := range chats {
			if ch, ok := chat.(*gotd.Channel); ok {
				if !ch.Broadcast || ch.Megagroup || ch.Left {
					continue
				}
				if len(channelSet) > 0 && !channelSet[ch.ID] {
					continue
				}
				if !seenChannels[ch.ID] {
					seenChannels[ch.ID] = true
					cleanUsername := strings.TrimPrefix(ch.Username, "@")
					targets = append(targets, targetChannel{
						ID:         ch.ID,
						AccessHash: ch.AccessHash,
						Title:      ch.Title,
						Username:   cleanUsername,
						Category:   "telegram",
					})
					if cs, ok := wm.(interface {
						SaveChannelMetadata(ctx context.Context, channelID int64, username, title string) error
					}); ok && wm != nil {
						_ = cs.SaveChannelMetadata(ctx, ch.ID, cleanUsername, ch.Title)
					}
				}
			}
		}

		if len(channelIDs) == 0 && len(targets) > 0 {
			if pruner, ok := wm.(interface {
				PruneChannelStateExcept(ctx context.Context, keepIDs []int64) error
			}); ok && wm != nil {
				keepIDs := make([]int64, len(targets))
				for i, t := range targets {
					keepIDs[i] = t.ID
				}
				_ = pruner.PruneChannelStateExcept(ctx, keepIDs)
			}
		}

		failedChannels := 0
		for _, target := range targets {
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
			}

			minID := watermarks[target.ID]
			history, err := FetchHistory(ctx, DefaultRPCTimeout, func(rpcCtx context.Context) (gotd.MessagesMessagesClass, error) {
				return api.MessagesGetHistory(rpcCtx, &gotd.MessagesGetHistoryRequest{
					Peer: &gotd.InputPeerChannel{
						ChannelID:  target.ID,
						AccessHash: target.AccessHash,
					},
					Limit: limitPerChannel,
					MinID: int(minID),
				})
			})
			if errors.Is(err, ErrFloodWaitExceeded) {
				return err
			}
			if err != nil {
				failedChannels++
				slog.Warn("failed to fetch telegram channel history", "channel_id", target.ID, "error", err)
				continue
			}

			var msgs []gotd.MessageClass
			switch h := history.(type) {
			case *gotd.MessagesChannelMessages:
				msgs = h.Messages
			case *gotd.MessagesMessages:
				msgs = h.Messages
			case *gotd.MessagesMessagesSlice:
				msgs = h.Messages
			}

			channelPosts, maxID := PostsFromMessagesWithChannel(target.ID, target.Username, msgs, minID)
			if maxID > minID {
				cursors[target.ID] = maxID
			}
			posts = append(posts, channelPosts...)

			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(JitterPace()):
			}
		}

		slog.Info("telegram fetch completed",
			"channels", len(targets),
			"failed", failedChannels,
			"posts", len(posts))
		if len(targets) > 0 && failedChannels == len(targets) {
			return fmt.Errorf("all %d telegram channel fetches failed", len(targets))
		}

		return nil
	})

	if errors.Is(err, context.Canceled) && ctx.Err() == nil {
		err = nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("telegram mtproto run: %w", err)
	}

	return posts, cursors, nil
}

// JitterPace returns a randomized delay between channel fetches.
func JitterPace() time.Duration {
	return time.Duration(1000+rand.Int64N(2000)) * time.Millisecond
}

// PostsFromMessagesWithChannel converts channel messages into posts with public or private URLs.
func PostsFromMessagesWithChannel(channelID int64, channelUsername string, msgs []gotd.MessageClass, minID int64) ([]Post, int64) {
	var posts []Post
	maxID := minID
	cleanUsername := strings.TrimPrefix(channelUsername, "@")
	for _, m := range msgs {
		msg, ok := m.(*gotd.Message)
		if !ok {
			continue
		}
		if int64(msg.ID) > maxID {
			maxID = int64(msg.ID)
		}
		if int64(msg.ID) <= minID || strings.TrimSpace(msg.Message) == "" {
			continue
		}

		text := msg.Message
		for _, ent := range msg.Entities {
			if textURL, ok := ent.(*gotd.MessageEntityTextURL); ok && textURL.URL != "" {
				if !strings.Contains(text, textURL.URL) {
					text += "\n" + textURL.URL
				}
			}
		}

		postID := fmt.Sprintf("tg:%d:%d", channelID, msg.ID)
		var postURL string
		if cleanUsername != "" {
			postURL = fmt.Sprintf("https://t.me/%s/%d", cleanUsername, msg.ID)
		} else {
			postURL = fmt.Sprintf("https://t.me/c/%d/%d", channelID, msg.ID)
		}

		posts = append(posts, Post{
			ID:        postID,
			ChannelID: channelID,
			Channel:   cleanUsername,
			Category:  "telegram",
			MessageID: int64(msg.ID),
			Text:      text,
			Date:      time.Unix(int64(msg.Date), 0).UTC(),
			URL:       postURL,
		})
	}
	return posts, maxID
}

func ShouldDrop(text string) (bool, string) {
	trimmed := strings.TrimSpace(text)
	if len([]rune(trimmed)) < 40 && len(FindAllURLs(trimmed)) == 0 {
		return true, "too_short"
	}
	return false, ""
}

// FindAllURLs extracts all HTTP/HTTPS links from text.
func FindAllURLs(text string) []string {
	return urlRegex.FindAllString(text, -1)
}

// FirstExternalURL returns the first non-Telegram URL found in the text.
func FirstExternalURL(text string) string {
	for _, u := range FindAllURLs(text) {
		if !strings.Contains(u, "t.me/") {
			return u
		}
	}
	return ""
}

// FirstApplyURL returns the first external non-Telegram URL, or a public Telegram contact URL if no external URL exists.
func FirstApplyURL(text string) string {
	ext := FirstExternalURL(text)
	if ext != "" {
		return ext
	}
	for _, u := range FindAllURLs(text) {
		if strings.Contains(u, "t.me/") && !strings.Contains(u, "t.me/c/") && !strings.Contains(u, "t.me/+") && !strings.Contains(u, "t.me/joinchat/") {
			return u
		}
	}
	return ""
}

// IsMultiVacancyDigest returns true if the post is explicitly a multi-vacancy digest or roundup.
func IsMultiVacancyDigest(text string) bool {
	firstLines := text
	if idx := strings.Index(text, "\n\n"); idx > 0 && idx < 300 {
		firstLines = text[:idx]
	}
	if digestKeywordRegex.MatchString(firstLines) {
		return true
	}

	if len(numberedVacancyRegex.FindAllString(text, -1)) >= 2 {
		return true
	}

	if len(vacancyURLRegex.FindAllString(text, -1)) >= 3 {
		return true
	}

	return false
}

// ScrapeWebText fetches an external URL via HTTP and extracts clean readable plain text from the HTML.
func ScrapeWebText(ctx context.Context, targetURL string) (string, error) {
	targetURL = strings.TrimSpace(targetURL)
	if targetURL == "" {
		return "", errors.New("empty URL")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return "", fmt.Errorf("create http request: %w", err)
	}

	req.Header.Set("User-Agent", defaultUserAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	req.Header.Set("Accept-Language", "ru,en;q=0.9")

	client := &http.Client{
		Timeout: 10 * time.Second,
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("fetch url: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("http status %d", resp.StatusCode)
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if err != nil {
		return "", fmt.Errorf("read body: %w", err)
	}
	body := string(bodyBytes)

	text := CleanHTML(body)

	if len([]rune(text)) < 50 {
		if meta := extractMetaDescription(body); meta != "" {
			text = meta
		}
	}

	if text == "" {
		return "", errors.New("no readable text found in page")
	}

	return limitRunes(text, 2500), nil
}

func extractReadableHTML(rawHTML string) string {
	noScripts := htmlScriptStyleRegex.ReplaceAllString(rawHTML, " ")
	noTags := htmlTagRegex.ReplaceAllString(noScripts, " ")
	unescaped := html.UnescapeString(noTags)

	lines := strings.Split(strings.ReplaceAll(unescaped, "\r\n", "\n"), "\n")
	var res []string
	for _, l := range lines {
		l = strings.TrimSpace(whitespaceRegex.ReplaceAllString(l, " "))
		if l != "" {
			res = append(res, l)
		}
	}
	return strings.Join(res, "\n")
}

func extractMetaDescription(rawHTML string) string {
	if m := metaDescRegex.FindStringSubmatch(rawHTML); len(m) > 1 {
		return strings.TrimSpace(html.UnescapeString(m[1]))
	}
	if m := metaDescAltRegex.FindStringSubmatch(rawHTML); len(m) > 1 {
		return strings.TrimSpace(html.UnescapeString(m[1]))
	}
	return ""
}

func limitRunes(text string, maxRunes int) string {
	runes := []rune(text)
	if len(runes) > maxRunes {
		return string(runes[:maxRunes]) + "..."
	}
	return text
}

type TGEngine struct {
	st        *Store
	configDir string
}

// NewTGEngine creates a new Telegram processing engine.
func NewTGEngine(st *Store, configDir string) *TGEngine {
	return &TGEngine{st: st, configDir: configDir}
}

// Run executes the complete ingestion, extraction, and evaluation cycle for Telegram channels.
// When channelIDs is non-empty, only those channels are ingested.
func (e *TGEngine) Run(ctx context.Context, limitPerChannel int, channelIDs []int64) (int, error) {
	if limitPerChannel <= 0 {
		limitPerChannel = 50
	}

	sessionPath := FindSession(e.configDir)
	if sessionPath == "" {
		slog.Info("no telegram session found, skipping ingestion")
		return 0, nil
	}

	storedID, _ := e.st.GetSetting(ctx, "tg_api_id")
	storedHash, _ := e.st.GetSetting(ctx, "tg_api_hash")
	appID, appHash := Credentials(storedID, storedHash)

	client := TGClient{
		AppID:       appID,
		AppHash:     appHash,
		SessionPath: sessionPath,
	}

	posts, cursors, err := client.FetchPosts(ctx, limitPerChannel, e.st, channelIDs)
	if err != nil {
		return 0, fmt.Errorf("fetch telegram posts: %w", err)
	}

	fetchedPerChannel := make(map[int64]int)
	processedPerChannel := make(map[int64]int)
	for _, post := range posts {
		fetchedPerChannel[post.ChannelID]++
	}

	for _, post := range posts {
		if ctx.Err() != nil {
			break
		}

		if err := e.ingestPost(ctx, post); err != nil {
			slog.Warn("ingest telegram post failed", "post_id", post.ID, "error", err)
			continue
		}
		processedPerChannel[post.ChannelID]++
	}

	committed := 0
	commitCtx, cancelCommit := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelCommit()
	for _, channelID := range CommitEligibleChannels(fetchedPerChannel, processedPerChannel) {
		messageID, ok := cursors[channelID]
		if !ok {
			continue
		}
		if err := e.st.SaveLastMessageID(commitCtx, channelID, messageID); err != nil {
			slog.Warn("save channel watermark failed", "channel_id", channelID, "error", err)
			continue
		}
		committed++
	}
	if len(cursors) > 0 {
		slog.Info("telegram watermarks committed",
			"channels_committed", committed,
			"channels_pending", len(cursors)-committed)
	}

	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	return e.ProcessPending(ctx)
}

// CommitEligibleChannels returns channels whose every fetched post was processed.
func CommitEligibleChannels(fetched, processed map[int64]int) []int64 {
	var eligible []int64
	for channelID, total := range fetched {
		if processed[channelID] == total {
			eligible = append(eligible, channelID)
		}
	}
	slices.Sort(eligible)
	return eligible
}

func (e *TGEngine) ingestPost(ctx context.Context, post Post) error {
	tgID := fmt.Sprintf("%d:%d", post.ChannelID, post.MessageID)
	if post.Channel != "" {
		tgID = fmt.Sprintf("%s:%d", strings.TrimPrefix(post.Channel, "@"), post.MessageID)
	}

	existingAd, _ := e.st.GetRawAd(ctx, post.ID)
	if existingAd != nil && existingAd.ProcessedAt != nil {
		return nil
	}
	if existingAd != nil && existingAd.ProcessedAt == nil {
		_ = e.st.PurgeAd(ctx, post.ID)
	}

	payloadBytes, err := json.Marshal(post)
	if err != nil {
		return err
	}
	rawAd := RawAd{
		ID:          post.ID,
		Source:      "telegram",
		TGID:        tgID,
		Category:    post.Category,
		Payload:     string(payloadBytes),
		PublishedAt: post.Date,
	}
	_, err = e.st.SaveRawAds(ctx, []RawAd{rawAd})
	return err
}

func (e *TGEngine) processPost(ctx context.Context, post Post) (int, error) {
	if err := e.ingestPost(ctx, post); err != nil {
		return 0, fmt.Errorf("ingest post: %w", err)
	}
	tgID := fmt.Sprintf("%d:%d", post.ChannelID, post.MessageID)
	if post.Channel != "" {
		tgID = fmt.Sprintf("%s:%d", strings.TrimPrefix(post.Channel, "@"), post.MessageID)
	}

	if drop, reason := ShouldDrop(post.Text); drop {
		slog.Debug("telegram ad dropped by filter", "id", post.ID, "reason", reason)
		_ = e.st.MarkAdProcessed(ctx, post.ID)
		return 0, nil
	}

	if !post.Date.IsZero() && time.Since(post.Date) > 72*time.Hour {
		slog.Debug("telegram ad dropped: stale", "id", post.ID, "date", post.Date)
		_ = e.st.MarkAdProcessed(ctx, post.ID)
		return 0, nil
	}

	text := post.Text
	extURL := FirstApplyURL(text)

	if extURL != "" && !strings.Contains(extURL, "t.me/") && len([]rune(strings.TrimSpace(text))) < 350 {
		scrapeCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
		scraped, err := ScrapeWebText(scrapeCtx, extURL)
		cancel()
		if err == nil && len([]rune(scraped)) >= 50 {
			text = fmt.Sprintf("%s\n\n%s", text, scraped)
		}
	}

	if IsMultiVacancyDigest(text) {
		vacancies, err := SplitDigest(ctx, e.st, text)
		if err != nil {
			return 0, fmt.Errorf("split multi-vacancy digest: %w", err)
		}
		if len(vacancies) == 0 {
			_ = e.st.MarkAdProcessed(ctx, post.ID)
			return 0, nil
		}
		saved := 0
		for idx, v := range vacancies {
			subID := fmt.Sprintf("%s#%d", post.ID, idx+1)
			isJob, err := IsJobAd(ctx, e.st, v.Text)
			if err != nil {
				return 0, fmt.Errorf("triage vacancy %d: %w", idx+1, err)
			}
			if !isJob {
				continue
			}

			extracted, err := ExtractJob(ctx, e.st, v.Text, "", "")
			if err != nil {
				return 0, fmt.Errorf("extract vacancy %d: %w", idx+1, err)
			}
			if !extracted.IsJob || strings.TrimSpace(extracted.Title) == "" {
				continue
			}

			targetURL := v.URL
			if targetURL == "" {
				targetURL = post.URL
			}
			if handled, _ := e.st.HandleDuplicate(ctx, subID, targetURL, extracted.Title, extracted.Company, 14); handled {
				continue
			}

			body := extracted.Summary
			if body == "" {
				body = v.Text
			}

			subTGID := tgID
			if subTGID != "" {
				subTGID = fmt.Sprintf("%s#%d", tgID, idx+1)
			}

			job := Job{
				AdsID:     subID,
				Title:     extracted.Title,
				Employer:  extracted.Company,
				WorkMode:  extracted.WorkMode,
				Salary:    "",
				Body:      body,
				TGID:      subTGID,
				Source:    "telegram",
				ExtraURLs: v.URL,
			}

			if err := EvaluateJob(ctx, e.st, &job); err != nil {
				return 0, fmt.Errorf("evaluate vacancy %d: %w", idx+1, err)
			}

			now := time.Now().UTC()
			subPost := Post{
				ID:        subID,
				ChannelID: post.ChannelID,
				Channel:   post.Channel,
				Category:  post.Category,
				MessageID: post.MessageID,
				Text:      v.Text,
				Date:      post.Date,
				URL:       v.URL,
			}
			if subPost.URL == "" {
				subPost.URL = post.URL
			}
			subBytes, _ := json.Marshal(subPost)
			subAd := RawAd{
				ID:          subID,
				Fingerprint: subID,
				Source:      "telegram",
				TGID:        subTGID,
				Category:    post.Category,
				Payload:     string(subBytes),
				PublishedAt: post.Date,
				ProcessedAt: &now,
			}
			if _, err := e.st.SaveRawAds(ctx, []RawAd{subAd}); err != nil {
				return 0, fmt.Errorf("save raw sub-ad %d: %w", idx+1, err)
			}

			if err := e.st.SaveJob(ctx, job); err != nil {
				slog.Error("failed to save digest job", "sub_id", subID, "error", err)
				return 0, fmt.Errorf("save digest job %s: %w", subID, err)
			}
			if job.IsEligible {
				saved++
			}
		}
		_ = e.st.MarkAdProcessed(ctx, post.ID)
		return saved, nil
	}

	isJob, err := IsJobAd(ctx, e.st, text)
	if err != nil {
		return 0, fmt.Errorf("triage post: %w", err)
	}
	if !isJob {
		_ = e.st.MarkAdProcessed(ctx, post.ID)
		return 0, nil
	}

	extracted, err := ExtractJob(ctx, e.st, text, "", "")
	if err != nil {
		return 0, fmt.Errorf("extract job: %w", err)
	}
	if !extracted.IsJob || strings.TrimSpace(extracted.Title) == "" {
		_ = e.st.MarkAdProcessed(ctx, post.ID)
		return 0, nil
	}

	if handled, _ := e.st.HandleDuplicate(ctx, post.ID, post.URL, extracted.Title, extracted.Company, 14); handled {
		return 0, nil
	}

	body := extracted.Summary
	if body == "" {
		body = text
	}

	job := Job{
		AdsID:     post.ID,
		Title:     extracted.Title,
		Employer:  extracted.Company,
		WorkMode:  extracted.WorkMode,
		Salary:    "",
		Body:      body,
		TGID:      tgID,
		Source:    "telegram",
		ExtraURLs: extURL,
	}

	if err := EvaluateJob(ctx, e.st, &job); err != nil {
		return 0, fmt.Errorf("evaluate job: %w", err)
	}

	if err := e.st.SaveJob(ctx, job); err != nil {
		return 0, fmt.Errorf("save job: %w", err)
	}

	_ = e.st.MarkAdProcessed(ctx, post.ID)
	if job.IsEligible {
		return 1, nil
	}
	return 0, nil
}

// ProcessPending drains and processes all pending Telegram raw ads.
func (e *TGEngine) ProcessPending(ctx context.Context) (int, error) {
	ads, err := e.st.GetPendingRawAds(ctx, 1000)
	if err != nil {
		return 0, fmt.Errorf("get pending raw ads: %w", err)
	}
	saved := 0
	for idx, ad := range ads {
		if ctx.Err() != nil {
			break
		}
		if ad.Source != "telegram" {
			continue
		}
		var post Post
		if err := json.Unmarshal([]byte(ad.Payload), &post); err != nil {
			slog.Warn("unmarshal raw ad payload failed", "ad_id", ad.ID, "error", err)
			continue
		}
		if post.ID == "" {
			post.ID = ad.ID
		}
		slog.Info("processing telegram post", "index", idx+1, "total", len(ads), "id", post.ID, "channel", post.Channel)
		n, err := e.processPost(ctx, post)
		if err != nil {
			slog.Warn("process telegram post failed", "post_id", post.ID, "error", err)
			continue
		}
		saved += n
	}
	return saved, nil
}

// ReprocessBetween re-evaluates all raw ads published between since and until.
func (e *TGEngine) ReprocessBetween(ctx context.Context, since, until time.Time) (int, error) {
	if err := e.st.ResetRawAdsBetween(ctx, since, until, "telegram"); err != nil {
		return 0, fmt.Errorf("reset ads between: %w", err)
	}
	return e.ProcessPending(ctx)
}

// ReprocessPending processes all pending raw Telegram ads without resetting already processed ones.
func (e *TGEngine) ReprocessPending(ctx context.Context) (int, error) {
	return e.ProcessPending(ctx)
}
