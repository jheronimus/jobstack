package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/crypto"
	"github.com/gotd/td/session"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/telegram/auth"
	"github.com/gotd/td/telegram/auth/qrlogin"
	gotd "github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
	_ "modernc.org/sqlite"
)

const (
	DefaultAppID      = 2040
	DefaultAppHash    = "b18441a1ff607e10a989891a5462e627"
	DefaultBotBaseURL = "https://api.telegram.org"

	DefaultRPCTimeout = 30 * time.Second
	FloodWaitBudget   = 90 * time.Second
)

var (
	ErrFloodWaitExceeded = errors.New("telegram flood wait exceeds fetch budget")

	resumeRegex = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?:#резюме|ищу\s+работу|обо\s+мне|открыт\s+к\s+предложениям|ищу\s+проект|в\s+поисках\s+работы|мо[её]\s+резюме)(?:$|[^\p{L}\p{N}])`)
	spamRegex   = regexp.MustCompile(`(?i)(?:^|[^\p{L}\p{N}])(?:airdrop|криптовалют|криптобиржа|казино|ставки\s+на\s+спорт|пассивный\s+доход|заработок\s+в\s+интернете|выплаты\s+каждый\s+день)(?:$|[^\p{L}\p{N}])`)

	urlRegex        = regexp.MustCompile(`https?://[^\s<>"'{}|\\^` + "`" + `]+`)
	tgPostLinkRegex = regexp.MustCompile(`(?i)https?://t\.me/(?:c/)?([a-zA-Z0-9_+]+)/(\d+)`)

	digestKeywordRegex   = regexp.MustCompile(`(?i)(?:дайджест|подборк[аи]|ваканси[йи]\s+недели|топ-\d+\s+вакансий|свежие\s+вакансии)`)
	numberedVacancyRegex = regexp.MustCompile(`(?m)^\s*(?:[1-9]\.|\d+\))\s+[^\n]+(?:https?://|–|-|—)`)
	vacancyURLRegex      = regexp.MustCompile(`(?i)(?:hh\.ru/vacancy/|careerspace\.app/job/|notion\.site/|tinkoff\.ru/career/|yandex\.ru/jobs/|[a-z0-9_-]+/vacanc(?:y|ies)/)`)

	hiringSignalRegex = regexp.MustCompile(`(?i)(?:` +
		`ваканси[яией]|` +
		`ищ[еи]м|` +
		`кого\s+ищут|` +
		`нанимаем|` +
		`требу[ею]тся|` +
		`в\s+поисках\s+(?:кандидата|человека|специалиста|сотрудника|лида|хеда|продакта|дизайнера|редактора)|` +
		`в\s+команд[уе]\s+(?:нужен|требуется|ищем)|` +
		`отклик(?:нуться|аться|нулись|нулся|и)?|` +
		`отклика(?:йтесь|ться|йся)|` +
		`резюме|` +
		`контакт[ы]?\s+для\s+(?:связи|отклика)|` +
		`писать\s+(?:в\s+лс|в\s+личку|на\s+почту|сюда)|` +
		`пиши(?:те)?\s+(?:в\s+лс|в\s+личку|на)|` +
		`we(?:'re|\s+are)\s+hiring|` +
		`job\s+opening|` +
		`apply\s+(?:here|now|at)|` +
		`send\s+cv|` +
		`(?:send|submit)\s+(?:your\s+)?resume` +
		`)`)

	atsURLRegex = regexp.MustCompile(`(?i)(?:` +
		`hh\.ru/|` +
		`careerspace\.app/|` +
		`remocate\.app/|` +
		`career\.[a-z0-9_-]+\.[a-z]+|` +
		`notion\.site/|` +
		`forms\.gle/|` +
		`docs\.google\.com/forms/|` +
		`huntflow\.ru|` +
		`potok\.io|` +
		`talantix\.ru|` +
		`lever\.co|` +
		`greenhouse\.io|` +
		`breezy\.hr|` +
		`/[a-z0-9_-]+/vacanc(?:y|ies)/|` +
		`/[a-z0-9_-]+/jobs?/` +
		`)`)

	htmlScriptStyleRegex = regexp.MustCompile(`(?is)<(?:script|style|svg|noscript)[^>]*>.*?</(?:script|style|svg|noscript)>`)
	metaDescRegex        = regexp.MustCompile(`(?i)<meta\s+[^>]*(?:name|property)=["'](?:og:description|description)["'][^>]*content=["']([^"']*)["']`)
	metaDescAltRegex     = regexp.MustCompile(`(?i)<meta\s+[^>]*content=["']([^"']*)["'][^>]*(?:name|property)=["'](?:og:description|description)["']`)
)

// FloodWaitAction tells the fetch loop how to react to a FLOOD_WAIT error.
type FloodWaitAction int

const (
	FloodWaitRetry FloodWaitAction = iota
	FloodWaitAbort
)

// PlanFloodWait maps a server-requested FLOOD_WAIT duration to an action.
func PlanFloodWait(wait time.Duration) FloodWaitAction {
	if wait > FloodWaitBudget {
		return FloodWaitAbort
	}
	return FloodWaitRetry
}

// HistoryInvoke issues one messages.getHistory request.
type HistoryInvoke func(ctx context.Context) (gotd.MessagesMessagesClass, error)

// Watermarks stores per-channel incremental fetch positions.
type Watermarks interface {
	LastMessageIDs(ctx context.Context) (map[int64]int64, error)
	SaveLastMessageID(ctx context.Context, channelID, messageID int64) error
}

// FetchHistory runs one channel history request under a per-RPC deadline,
// retrying once after a budgeted FLOOD_WAIT.
func FetchHistory(ctx context.Context, rpcTimeout time.Duration, invoke HistoryInvoke) (gotd.MessagesMessagesClass, error) {
	history, err := invokeRPC(ctx, rpcTimeout, invoke)
	if err == nil {
		return history, nil
	}

	wait, ok := tgerr.AsFloodWait(err)
	if !ok {
		return nil, err
	}
	slog.Info("telegram flood wait encountered, backing off", "duration", wait)
	if PlanFloodWait(wait) == FloodWaitAbort {
		return nil, fmt.Errorf("%w: %s", ErrFloodWaitExceeded, wait)
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(wait):
	}
	return invokeRPC(ctx, rpcTimeout, invoke)
}

func invokeRPC[T any](ctx context.Context, rpcTimeout time.Duration, invoke func(context.Context) (T, error)) (T, error) {
	if rpcTimeout <= 0 {
		rpcTimeout = DefaultRPCTimeout
	}
	rpcCtx, cancel := context.WithTimeout(ctx, rpcTimeout)
	defer cancel()
	return invoke(rpcCtx)
}

// Post represents a single raw post retrieved from a Telegram channel.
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

// QRAuth represents the state of an in-progress QR login session.
type QRAuth struct {
	URL        string
	Token      string
	ExpiresAt  time.Time
	IsComplete bool
}

// DialogInfo represents an active Telegram channel or group dialog.
type DialogInfo struct {
	ID         int64  `json:"id"`
	AccessHash int64  `json:"access_hash"`
	Title      string `json:"title"`
	Username   string `json:"username,omitempty"`
	IsChannel  bool   `json:"is_channel"`
	IsGroup    bool   `json:"is_group"`
}

// TGPostRef represents a parsed Telegram internal post link.
type TGPostRef struct {
	Channel string
	MsgID   string
	URL     string
}

// HasHiringSignals verifies that the post contains explicit hiring signals, ATS/job board links, or multi-vacancy lists.
func HasHiringSignals(text string) bool {
	if hiringSignalRegex.MatchString(text) {
		return true
	}
	if atsURLRegex.MatchString(text) {
		return true
	}
	if IsMultiVacancyDigest(text) {
		return true
	}
	return false
}

// ShouldDrop deterministically evaluates whether a raw posting is spam, resume, or junk.
func ShouldDrop(text string) (bool, string) {
	trimmed := strings.TrimSpace(text)

	if resumeRegex.MatchString(trimmed) {
		return true, "resume"
	}

	if spamRegex.MatchString(trimmed) {
		return true, "spam"
	}

	if len([]rune(trimmed)) < 100 && len(FindAllURLs(trimmed)) == 0 {
		return true, "short"
	}

	if !HasHiringSignals(trimmed) {
		return true, "no_hiring_signal"
	}

	return false, ""
}

// FindAllURLs extracts all HTTP/HTTPS links from text.
func FindAllURLs(text string) []string {
	return urlRegex.FindAllString(text, -1)
}

// FindExternalURLs returns all URLs that do not point to Telegram (t.me).
func FindExternalURLs(text string) []string {
	var ext []string
	for _, u := range FindAllURLs(text) {
		if !strings.Contains(u, "t.me/") {
			ext = append(ext, u)
		}
	}
	return ext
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

// FindTelegramPostLinks extracts internal Telegram message links from text.
func FindTelegramPostLinks(text string) []TGPostRef {
	matches := tgPostLinkRegex.FindAllStringSubmatch(text, -1)
	var refs []TGPostRef
	seen := make(map[string]bool)
	for _, m := range matches {
		if len(m) >= 3 {
			key := fmt.Sprintf("%s/%s", m[1], m[2])
			if !seen[key] {
				seen[key] = true
				refs = append(refs, TGPostRef{
					Channel: m[1],
					MsgID:   m[2],
					URL:     m[0],
				})
			}
		}
	}
	return refs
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

	text := extractReadableHTML(body)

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

// TGClient coordinates both Telegram Bot API and MTProto operations.
type TGClient struct {
	AppID       int
	AppHash     string
	SessionPath string

	BotToken   string
	ChatID     int64
	BotBaseURL string
	HTTPClient *http.Client

	mu       sync.Mutex
	activeQR *QRAuth
}

// NewTGClient creates a new TGClient configured for Telegram Bot and MTProto interactions.
func NewTGClient(botToken string, chatID int64) *TGClient {
	return NewTGClientWithBaseURL(DefaultBotBaseURL, botToken, chatID)
}

// NewTGClientWithBaseURL creates a TGClient with a custom Telegram Bot API base URL.
func NewTGClientWithBaseURL(botBaseURL, botToken string, chatID int64) *TGClient {
	if botBaseURL == "" {
		botBaseURL = DefaultBotBaseURL
	}
	return &TGClient{
		AppID:      DefaultAppID,
		AppHash:    DefaultAppHash,
		BotBaseURL: strings.TrimRight(botBaseURL, "/"),
		BotToken:   botToken,
		ChatID:     chatID,
		HTTPClient: &http.Client{Timeout: 15 * time.Second},
	}
}

// FindSession returns the first usable Telegram session file in configDir,
// falling back to daemon-wide locations only when configDir is empty.
func FindSession(configDir string) string {
	if configDir != "" {
		candidates := []string{
			filepath.Join(configDir, "telegram.session"),
			filepath.Join(configDir, "tg_session.session"),
			filepath.Join(configDir, "telethon.session"),
		}
		for _, candidate := range candidates {
			if fi, err := os.Stat(candidate); err == nil && !fi.IsDir() && fi.Size() > 0 {
				return candidate
			}
		}
		return ""
	}

	var candidates []string
	candidates = append(candidates, "/etc/jobstack/telegram.session")
	if homeDir, err := os.UserHomeDir(); err == nil && homeDir != "" {
		candidates = append(candidates, filepath.Join(homeDir, ".config", "jobstack", "telegram.session"))
	}
	for _, candidate := range candidates {
		if fi, err := os.Stat(candidate); err == nil && !fi.IsDir() && fi.Size() > 0 {
			return candidate
		}
	}
	return ""
}

// Credentials returns the Telegram app ID and hash.
func Credentials(storedID, storedHash string) (int, string) {
	appID, _ := strconv.Atoi(os.Getenv("TG_API_ID"))
	appHash := os.Getenv("TG_API_HASH")
	if appID == 0 {
		appID, _ = strconv.Atoi(storedID)
	}
	if appHash == "" {
		appHash = storedHash
	}
	return appID, appHash
}

// Auth verifies that an existing session file is present and actively authenticated.
func (c *TGClient) Auth(ctx context.Context) error {
	sessionPath := c.SessionPath
	if sessionPath == "" {
		return errors.New("telegram session path is empty")
	}

	fi, err := os.Stat(sessionPath)
	if err != nil || fi.Size() == 0 {
		return errors.New("telegram session file does not exist or is empty")
	}

	storage, err := c.buildSessionStorage(ctx)
	if err != nil {
		return fmt.Errorf("load session storage: %w", err)
	}

	appID := c.AppID
	if appID == 0 {
		appID = DefaultAppID
	}
	appHash := c.AppHash
	if appHash == "" {
		appHash = DefaultAppHash
	}

	client := telegram.NewClient(appID, appHash, telegram.Options{
		SessionStorage: storage,
	})

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var authErr error
	err = client.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		status, err := client.Auth().Status(runCtx)
		if err != nil {
			authErr = fmt.Errorf("check auth status: %w", err)
			return authErr
		}
		if !status.Authorized {
			authErr = errors.New("session exists but is not authorized")
			return authErr
		}
		return nil
	})
	if authErr != nil {
		return authErr
	}
	if errors.Is(err, context.Canceled) && ctx.Err() == nil {
		return nil
	}
	return err
}

// FetchDialogs connects via MTProto and returns all active channels and groups.
func (c *TGClient) FetchDialogs(ctx context.Context) ([]DialogInfo, error) {
	if c.SessionPath == "" {
		return nil, errors.New("cannot fetch telegram dialogs: session path not configured")
	}

	storage, err := c.buildSessionStorage(ctx)
	if err != nil {
		return nil, err
	}

	appID := c.AppID
	if appID == 0 {
		appID = DefaultAppID
	}
	appHash := c.AppHash
	if appHash == "" {
		appHash = DefaultAppHash
	}

	client := telegram.NewClient(appID, appHash, telegram.Options{
		SessionStorage: storage,
	})

	var result []DialogInfo
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	err = client.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		api := client.API()

		var offsetPeer gotd.InputPeerClass = &gotd.InputPeerEmpty{}
		var offsetID int
		var offsetDate int
		seen := make(map[int64]bool)

		for {
			dialogs, err := invokeRPC(ctx, DefaultRPCTimeout, func(rpcCtx context.Context) (gotd.MessagesDialogsClass, error) {
				return api.MessagesGetDialogs(rpcCtx, &gotd.MessagesGetDialogsRequest{
					OffsetPeer: offsetPeer,
					OffsetID:   offsetID,
					OffsetDate: offsetDate,
					Limit:      100,
				})
			})
			if err != nil {
				return fmt.Errorf("load telegram dialogs: %w", err)
			}

			var (
				chats    []gotd.ChatClass
				messages []gotd.MessageClass
				dlgs     []gotd.DialogClass
			)
			switch d := dialogs.(type) {
			case *gotd.MessagesDialogs:
				chats = d.Chats
				messages = d.Messages
				dlgs = d.Dialogs
			case *gotd.MessagesDialogsSlice:
				chats = d.Chats
				messages = d.Messages
				dlgs = d.Dialogs
			}

			for _, chat := range chats {
				if ch, ok := chat.(*gotd.Channel); ok {
					if seen[ch.ID] || ch.Left {
						continue
					}
					seen[ch.ID] = true
					result = append(result, DialogInfo{
						ID:         ch.ID,
						AccessHash: ch.AccessHash,
						Title:      ch.Title,
						Username:   ch.Username,
						IsChannel:  ch.Broadcast,
						IsGroup:    ch.Megagroup || !ch.Broadcast,
					})
				}
			}

			if len(dlgs) == 0 || len(messages) == 0 {
				break
			}
			if _, isSlice := dialogs.(*gotd.MessagesDialogsSlice); !isSlice {
				break
			}

			lastMsg := messages[len(messages)-1]
			lastDate := 0
			lastMsgID := 0
			if m, ok := lastMsg.(*gotd.Message); ok {
				lastDate = m.Date
				lastMsgID = m.ID
			} else if m, ok := lastMsg.(*gotd.MessageService); ok {
				lastDate = m.Date
				lastMsgID = m.ID
			}
			if lastMsgID == 0 || (lastMsgID == offsetID && lastDate == offsetDate) {
				break
			}
			offsetID = lastMsgID
			offsetDate = lastDate

			lastDlg := dlgs[len(dlgs)-1]
			if d, ok := lastDlg.(*gotd.Dialog); ok {
				switch p := d.Peer.(type) {
				case *gotd.PeerChannel:
					var hash int64
					for _, c := range chats {
						if ch, ok := c.(*gotd.Channel); ok && ch.ID == p.ChannelID {
							hash = ch.AccessHash
							break
						}
					}
					offsetPeer = &gotd.InputPeerChannel{ChannelID: p.ChannelID, AccessHash: hash}
				case *gotd.PeerChat:
					offsetPeer = &gotd.InputPeerChat{ChatID: p.ChatID}
				case *gotd.PeerUser:
					offsetPeer = &gotd.InputPeerUser{UserID: p.UserID}
				default:
					offsetPeer = &gotd.InputPeerEmpty{}
				}
			}
		}

		return nil
	})

	if err != nil && !errors.Is(err, context.Canceled) {
		return nil, err
	}
	return result, nil
}

// LeaveChannel leaves a channel or supergroup by channel ID and access hash.
func (c *TGClient) LeaveChannel(ctx context.Context, channelID int64, accessHash int64) error {
	storage, err := c.buildSessionStorage(ctx)
	if err != nil {
		return err
	}
	appID := c.AppID
	if appID == 0 {
		appID = DefaultAppID
	}
	appHash := c.AppHash
	if appHash == "" {
		appHash = DefaultAppHash
	}

	client := telegram.NewClient(appID, appHash, telegram.Options{
		SessionStorage: storage,
	})
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	return client.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		api := client.API()
		_, err := invokeRPC(ctx, DefaultRPCTimeout, func(rpcCtx context.Context) (gotd.UpdatesClass, error) {
			return api.ChannelsLeaveChannel(rpcCtx, &gotd.InputChannel{
				ChannelID:  channelID,
				AccessHash: accessHash,
			})
		})
		return err
	})
}

// JoinInvite joins a private Telegram channel or group via an invite link
// (https://t.me/+HASH or https://t.me/joinchat/HASH) or a bare invite hash,
// returning the title of the chat that was joined.
func (c *TGClient) JoinInvite(ctx context.Context, invite string) (string, error) {
	hash, ok := InviteHashFromLink(invite)
	if !ok {
		return "", fmt.Errorf("invalid invite link or hash: %q", invite)
	}

	storage, err := c.buildSessionStorage(ctx)
	if err != nil {
		return "", err
	}
	appID := c.AppID
	if appID == 0 {
		appID = DefaultAppID
	}
	appHash := c.AppHash
	if appHash == "" {
		appHash = DefaultAppHash
	}

	client := telegram.NewClient(appID, appHash, telegram.Options{
		SessionStorage: storage,
	})

	var title string
	var peer gotd.InputPeerClass
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	err = client.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		api := client.API()
		_, err := invokeRPC(ctx, DefaultRPCTimeout, func(rpcCtx context.Context) (gotd.MessagesChatInviteJoinResultClass, error) {
			res, err := api.MessagesImportChatInvite(rpcCtx, hash)
			if err != nil {
				return nil, err
			}
			if ok, isOk := res.(*gotd.MessagesChatInviteJoinResultOk); isOk {
				title = ChatTitleFromUpdates(ok.Updates)
				peer = InputPeerFromUpdates(ok.Updates)
			}
			return res, nil
		})
		if err != nil {
			return err
		}
		muteJoinedPeer(ctx, api, peer, title)
		return nil
	})
	return title, err
}

// IsInviteTarget reports whether the target is a private invite link
// (https://t.me/+HASH or t.me/joinchat/HASH) as opposed to a public username.
func IsInviteTarget(target string) bool {
	s := strings.TrimSpace(target)
	for _, prefix := range []string{"https://t.me/", "http://t.me/", "t.me/"} {
		if strings.HasPrefix(s, prefix) {
			s = strings.TrimPrefix(s, prefix)
			break
		}
	}
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	return strings.HasPrefix(s, "+") || strings.HasPrefix(s, "joinchat/")
}

// InviteHashFromLink extracts the invite hash from a t.me private invite link
// (https://t.me/+HASH or t.me/joinchat/HASH).
func InviteHashFromLink(link string) (string, bool) {
	if !IsInviteTarget(link) {
		return "", false
	}
	s := strings.TrimSpace(link)
	for _, prefix := range []string{"https://t.me/", "http://t.me/", "t.me/"} {
		if strings.HasPrefix(s, prefix) {
			s = strings.TrimPrefix(s, prefix)
			break
		}
	}
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	if rest, found := strings.CutPrefix(s, "+"); found {
		return rest, rest != ""
	}
	rest, found := strings.CutPrefix(s, "joinchat/")
	return rest, found && rest != ""
}

// ChatTitleFromUpdates extracts the chat title from a join or import response.
func ChatTitleFromUpdates(upd gotd.UpdatesClass) string {
	updates, ok := upd.(*gotd.Updates)
	if !ok {
		return ""
	}
	for _, chat := range updates.Chats {
		switch ch := chat.(type) {
		case *gotd.Chat:
			return ch.Title
		case *gotd.Channel:
			return ch.Title
		}
	}
	return ""
}

// JoinUsername joins a public Telegram channel or group by @username or t.me link,
// returning the title of the chat that was joined.
func (c *TGClient) JoinUsername(ctx context.Context, target string) (string, error) {
	username, ok := UsernameFromTarget(target)
	if !ok {
		return "", fmt.Errorf("invalid public channel username or link: %q", target)
	}

	storage, err := c.buildSessionStorage(ctx)
	if err != nil {
		return "", err
	}
	appID := c.AppID
	if appID == 0 {
		appID = DefaultAppID
	}
	appHash := c.AppHash
	if appHash == "" {
		appHash = DefaultAppHash
	}

	client := telegram.NewClient(appID, appHash, telegram.Options{
		SessionStorage: storage,
	})

	var title string
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	err = client.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		api := client.API()
		resolved, err := invokeRPC(ctx, DefaultRPCTimeout, func(rpcCtx context.Context) (*gotd.ContactsResolvedPeer, error) {
			return api.ContactsResolveUsername(rpcCtx, &gotd.ContactsResolveUsernameRequest{Username: username})
		})
		if err != nil {
			return err
		}
		peer, ok := resolved.Peer.(*gotd.PeerChannel)
		if !ok {
			return fmt.Errorf("%q did not resolve to a channel or group", username)
		}
		var accessHash int64
		for _, chat := range resolved.Chats {
			if ch, isChannel := chat.(*gotd.Channel); isChannel && ch.ID == peer.ChannelID {
				accessHash = ch.AccessHash
				break
			}
		}
		_, err = invokeRPC(ctx, DefaultRPCTimeout, func(rpcCtx context.Context) (gotd.MessagesChatInviteJoinResultClass, error) {
			res, err := api.ChannelsJoinChannel(rpcCtx, &gotd.InputChannel{
				ChannelID:  peer.ChannelID,
				AccessHash: accessHash,
			})
			if err != nil {
				return nil, err
			}
			if ok, isOk := res.(*gotd.MessagesChatInviteJoinResultOk); isOk {
				title = ChatTitleFromUpdates(ok.Updates)
			}
			return res, nil
		})
		if err != nil {
			return err
		}
		muteJoinedPeer(ctx, api, &gotd.InputPeerChannel{ChannelID: peer.ChannelID, AccessHash: accessHash}, title)
		return nil
	})
	return title, err
}

// UsernameFromTarget extracts a public channel username from an @name handle,
// a t.me/name link, or a bare name.
func UsernameFromTarget(target string) (string, bool) {
	s := strings.TrimSpace(target)
	for _, prefix := range []string{"https://t.me/", "http://t.me/", "t.me/"} {
		if strings.HasPrefix(s, prefix) {
			s = strings.TrimPrefix(s, prefix)
			break
		}
	}
	if i := strings.IndexAny(s, "?#"); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimPrefix(s, "@")
	if s == "" || strings.HasPrefix(s, "+") || strings.ContainsAny(s, "/ ") {
		return "", false
	}
	return s, true
}

// InputPeerFromUpdates returns the input peer of the first chat in a join
// response, or nil when the updates carry no chat.
func InputPeerFromUpdates(upd gotd.UpdatesClass) gotd.InputPeerClass {
	updates, ok := upd.(*gotd.Updates)
	if !ok {
		return nil
	}
	for _, chat := range updates.Chats {
		switch ch := chat.(type) {
		case *gotd.Channel:
			return &gotd.InputPeerChannel{ChannelID: ch.ID, AccessHash: ch.AccessHash}
		case *gotd.Chat:
			return &gotd.InputPeerChat{ChatID: ch.ID}
		}
	}
	return nil
}

// MuteUntilForever returns a mute timestamp that Telegram clients render as "forever".
func MuteUntilForever() int {
	return int(math.MaxInt32)
}

// MuteChannel disables notifications for a channel or group by ID and access hash.
func (c *TGClient) MuteChannel(ctx context.Context, channelID int64, accessHash int64) error {
	storage, err := c.buildSessionStorage(ctx)
	if err != nil {
		return err
	}
	appID := c.AppID
	if appID == 0 {
		appID = DefaultAppID
	}
	appHash := c.AppHash
	if appHash == "" {
		appHash = DefaultAppHash
	}

	client := telegram.NewClient(appID, appHash, telegram.Options{
		SessionStorage: storage,
	})
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	return client.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		api := client.API()
		return mutePeerRPC(ctx, api, &gotd.InputPeerChannel{ChannelID: channelID, AccessHash: accessHash})
	})
}

// mutePeerRPC sets the "muted forever" notification setting for the peer.
func mutePeerRPC(ctx context.Context, api *gotd.Client, peer gotd.InputPeerClass) error {
	_, err := invokeRPC(ctx, DefaultRPCTimeout, func(rpcCtx context.Context) (bool, error) {
		return api.AccountUpdateNotifySettings(rpcCtx, &gotd.AccountUpdateNotifySettingsRequest{
			Peer: &gotd.InputNotifyPeer{Peer: peer},
			Settings: gotd.InputPeerNotifySettings{
				MuteUntil: MuteUntilForever(),
			},
		})
	})
	return err
}

// muteJoinedPeer disables notifications for a freshly joined chat so that other
// clients on this account stay quiet; failures are logged but do not fail the join.
func muteJoinedPeer(ctx context.Context, api *gotd.Client, peer gotd.InputPeerClass, title string) {
	if peer == nil {
		slog.Warn("joined chat could not be muted: no peer in response", "title", title)
		return
	}
	if err := mutePeerRPC(ctx, api, peer); err != nil {
		slog.Warn("joined chat could not be muted", "title", title, "error", err)
		return
	}
	slog.Info("joined chat muted", "title", title)
}

// FetchPosts connects to Telegram via MTProto and fetches posts newer than watermarks.
// When channelIDs is non-empty, only those channels are fetched.
func (c *TGClient) FetchPosts(ctx context.Context, limitPerChannel int, wm Watermarks, channelIDs []int64) ([]Post, map[int64]int64, error) {
	if limitPerChannel <= 0 {
		limitPerChannel = 50
	}

	if c.SessionPath == "" {
		return nil, nil, errors.New("cannot fetch telegram posts: session path not configured")
	}

	var watermarks map[int64]int64

	storage, err := c.buildSessionStorage(ctx)
	if err != nil {
		return nil, nil, err
	}
	if wm != nil {
		watermarks, err = wm.LastMessageIDs(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("load channel watermarks: %w", err)
		}
	}

	appID := c.AppID
	if appID == 0 {
		appID = DefaultAppID
	}
	appHash := c.AppHash
	if appHash == "" {
		appHash = DefaultAppHash
	}

	client := telegram.NewClient(appID, appHash, telegram.Options{
		SessionStorage: storage,
	})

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

// PostsFromMessages converts channel messages into posts using fallback private channel URLs.
func PostsFromMessages(channelID int64, msgs []gotd.MessageClass, minID int64) ([]Post, int64) {
	return PostsFromMessagesWithChannel(channelID, "", msgs, minID)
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

// Send delivers a text message to the configured ChatID via Telegram Bot API with HTML parse mode.
func (c *TGClient) Send(ctx context.Context, message string) error {
	if c.BotToken == "" {
		return errors.New("telegram bot token is empty")
	}
	if c.ChatID == 0 {
		return errors.New("telegram chat ID is zero")
	}

	return c.sendMessage(ctx, c.ChatID, message, "HTML")
}

func (c *TGClient) sendMessage(ctx context.Context, chatID int64, text, parseMode string) error {
	baseURL := c.BotBaseURL
	if baseURL == "" {
		baseURL = DefaultBotBaseURL
	}

	payload := map[string]any{
		"chat_id": chatID,
		"text":    text,
	}
	if parseMode != "" {
		payload["parse_mode"] = parseMode
	}

	jsonBytes, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	apiURL := fmt.Sprintf("%s/bot%s/sendMessage", baseURL, c.BotToken)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewReader(jsonBytes))
	if err != nil {
		return fmt.Errorf("create send request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("send message: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		if parseMode != "" {
			slog.Warn("telegram HTML parse error, retrying as plain text", "status", resp.StatusCode)
			return c.sendMessage(ctx, chatID, text, "")
		}
		return fmt.Errorf("telegram API error HTTP %d: %s", resp.StatusCode, string(respBody))
	}

	var tgResp struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(respBody, &tgResp); err == nil && !tgResp.OK {
		return fmt.Errorf("telegram API error: %s", tgResp.Description)
	}

	return nil
}

// CheckHealth verifies reachability of the Telegram Bot API or proxy endpoint.
func (c *TGClient) CheckHealth(ctx context.Context) (HealthStatus, error) {
	baseURL := c.BotBaseURL
	if baseURL == "" {
		baseURL = DefaultBotBaseURL
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL, nil)
	if err != nil {
		return HealthStatus{
			IsHealthy: false,
			Message:   fmt.Sprintf("create health request: %v", err),
		}, err
	}

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return HealthStatus{
			IsHealthy: false,
			Message:   fmt.Sprintf("Telegram API недоступен (%s)", baseURL),
		}, err
	}
	_ = resp.Body.Close()

	return HealthStatus{
		IsHealthy: true,
		Message:   "Telegram API и прокси активны",
	}, nil
}

// StartQRAuth begins an interactive QR login flow via MTProto.
func (c *TGClient) StartQRAuth(ctx context.Context) (*QRAuth, error) {
	c.mu.Lock()
	if c.activeQR != nil && time.Now().Before(c.activeQR.ExpiresAt) && !c.activeQR.IsComplete {
		defer c.mu.Unlock()
		return c.activeQR, nil
	}

	qrSession := &QRAuth{
		ExpiresAt: time.Now().Add(60 * time.Second),
	}
	c.activeQR = qrSession
	c.mu.Unlock()

	storage, err := c.buildSessionStorage(ctx)
	if err != nil {
		return nil, err
	}

	dispatcher := gotd.NewUpdateDispatcher()
	client := telegram.NewClient(c.AppID, c.AppHash, telegram.Options{
		SessionStorage: storage,
		UpdateHandler:  dispatcher,
	})

	loggedIn := qrlogin.OnLoginToken(dispatcher)

	go func() {
		bgCtx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()

		_ = client.Run(bgCtx, func(ctx context.Context) error {
			qrObj := client.QR()
			show := func(ctx context.Context, token qrlogin.Token) error {
				c.mu.Lock()
				qrSession.URL = token.URL()
				qrSession.Token = token.String()
				qrSession.ExpiresAt = token.Expires()
				c.mu.Unlock()
				return nil
			}

			_, err := qrObj.Auth(ctx, loggedIn, show)
			c.mu.Lock()
			defer c.mu.Unlock()

			if err != nil {
				return err
			}

			qrSession.IsComplete = true
			return nil
		})
	}()

	for range 30 {
		time.Sleep(100 * time.Millisecond)
		c.mu.Lock()
		if qrSession.URL != "" {
			c.mu.Unlock()
			break
		}
		c.mu.Unlock()
	}

	return qrSession, nil
}

// StartPhoneAuth requests a login code and returns Telegram's code hash.
func (c *TGClient) StartPhoneAuth(ctx context.Context, phone string) (string, error) {
	storage, err := c.buildSessionStorage(ctx)
	if err != nil {
		return "", err
	}

	client := telegram.NewClient(c.AppID, c.AppHash, telegram.Options{
		SessionStorage: storage,
	})

	var codeHash string
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var sendErr error
	err = client.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		sent, err := client.Auth().SendCode(runCtx, phone, auth.SendCodeOptions{})
		if err != nil {
			sendErr = err
			return err
		}
		switch s := sent.(type) {
		case *gotd.AuthSentCode:
			codeHash = s.PhoneCodeHash
		case *gotd.AuthSentCodeSuccess:
			codeHash = "success"
		default:
			sendErr = errors.New("unexpected auth response from telegram")
			return sendErr
		}
		return nil
	})

	if sendErr != nil {
		return "", sendErr
	}
	if errors.Is(err, context.Canceled) && ctx.Err() == nil {
		err = nil
	}
	if err != nil {
		return "", err
	}

	return codeHash, nil
}

// CompletePhoneAuth signs in with a login code and optional 2FA password.
func (c *TGClient) CompletePhoneAuth(
	ctx context.Context,
	phone, code, phoneCodeHash, password string,
) error {
	storage, err := c.buildSessionStorage(ctx)
	if err != nil {
		return err
	}

	client := telegram.NewClient(c.AppID, c.AppHash, telegram.Options{
		SessionStorage: storage,
	})

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var signErr error
	err = client.Run(runCtx, func(runCtx context.Context) error {
		defer cancel()
		_, err := client.Auth().SignIn(runCtx, phone, code, phoneCodeHash)
		signErr = err
		return err
	})
	if signErr != nil {
		return signErr
	}
	if errors.Is(err, context.Canceled) && ctx.Err() == nil {
		err = nil
	}
	if err == nil || password == "" {
		return err
	}

	passwordClient := telegram.NewClient(c.AppID, c.AppHash, telegram.Options{
		SessionStorage: storage,
	})
	pwdCtx, pwdCancel := context.WithCancel(ctx)
	defer pwdCancel()
	var pwdErr error
	err = passwordClient.Run(pwdCtx, func(pwdCtx context.Context) error {
		defer pwdCancel()
		_, err := passwordClient.Auth().Password(pwdCtx, password)
		pwdErr = err
		return err
	})
	if pwdErr != nil {
		return pwdErr
	}
	if errors.Is(err, context.Canceled) && ctx.Err() == nil {
		return nil
	}
	return err
}

func (c *TGClient) buildSessionStorage(ctx context.Context) (session.Storage, error) {
	if c.SessionPath == "" {
		return nil, errors.New("empty session path")
	}

	if strings.HasSuffix(c.SessionPath, ".session") {
		sessData, err := loadTelethonSession(ctx, c.SessionPath)
		if err == nil && sessData != nil {
			memStorage := &session.StorageMemory{}
			loader := &session.Loader{Storage: memStorage}
			if err := loader.Save(ctx, sessData); err != nil {
				return nil, fmt.Errorf("save session to memory: %w", err)
			}
			return memStorage, nil
		}
	}

	dir := filepath.Dir(c.SessionPath)
	_ = os.MkdirAll(dir, 0755)
	return &session.FileStorage{Path: c.SessionPath}, nil
}

func loadTelethonSession(ctx context.Context, sessionPath string) (*session.Data, error) {
	dsn := sessionPath
	if !strings.Contains(dsn, "mode=ro") && !strings.Contains(dsn, ":memory:") {
		if strings.Contains(dsn, "?") {
			dsn += "&mode=ro"
		} else {
			dsn += "?mode=ro"
		}
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()

	var (
		serverAddr string
		port       int
		authKey    []byte
	)

	err = db.QueryRowContext(ctx, "SELECT server_address, port, auth_key FROM sessions LIMIT 1").Scan(&serverAddr, &port, &authKey)
	if err != nil {
		return nil, err
	}
	if len(authKey) != 256 {
		return nil, fmt.Errorf("invalid auth key length: %d", len(authKey))
	}

	var key crypto.Key
	copy(key[:], authKey)
	authKeyWithID := key.WithID()

	dc := 2
	switch {
	case strings.HasPrefix(serverAddr, "149.154.175.50"):
		dc = 1
	case strings.HasPrefix(serverAddr, "149.154.167.50") || strings.HasPrefix(serverAddr, "149.154.167.51"):
		dc = 2
	case strings.HasPrefix(serverAddr, "149.154.175.100"):
		dc = 3
	case strings.HasPrefix(serverAddr, "149.154.167.91"):
		dc = 4
	case strings.HasPrefix(serverAddr, "91.108.56.165"):
		dc = 5
	}

	return &session.Data{
		DC:        dc,
		Addr:      fmt.Sprintf("%s:%d", serverAddr, port),
		AuthKey:   authKeyWithID.Value[:],
		AuthKeyID: authKeyWithID.ID[:],
	}, nil
}

// --- Telegram Pipeline Engine ---

// TGEngine orchestrates Telegram ingestion, web scraping, LLM extraction, evaluation, and storage.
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

	savedCount := 0
	fetchedPerChannel := make(map[int64]int)
	processedPerChannel := make(map[int64]int)
	for _, post := range posts {
		fetchedPerChannel[post.ChannelID]++
	}

	for _, post := range posts {
		if ctx.Err() != nil {
			break
		}

		n, err := e.processPost(ctx, post)
		if err != nil {
			slog.Warn("process telegram post failed", "post_id", post.ID, "error", err)
			continue
		}
		processedPerChannel[post.ChannelID]++
		savedCount += n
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
		return savedCount, ctx.Err()
	}
	return savedCount, nil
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

func (e *TGEngine) processPost(ctx context.Context, post Post) (int, error) {
	tgID := fmt.Sprintf("%d:%d", post.ChannelID, post.MessageID)
	if post.Channel != "" {
		tgID = fmt.Sprintf("%s:%d", strings.TrimPrefix(post.Channel, "@"), post.MessageID)
	}

	existingAd, _ := e.st.GetRawAd(ctx, post.ID)
	if existingAd != nil && existingAd.ProcessedAt != nil {
		return 0, nil
	}
	if existingAd != nil && existingAd.ProcessedAt == nil {
		_ = e.st.PurgeAd(ctx, post.ID)
	}

	payloadBytes, _ := json.Marshal(post)
	rawAd := RawAd{
		ID:          post.ID,
		Source:      "telegram",
		TGID:        tgID,
		Category:    post.Category,
		Payload:     string(payloadBytes),
		PublishedAt: post.Date,
	}
	if _, err := e.st.SaveRawAds(ctx, []RawAd{rawAd}); err != nil {
		return 0, fmt.Errorf("save raw ad: %w", err)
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

			eval, err := EvaluateJob(ctx, e.st, job)
			if err != nil {
				return 0, fmt.Errorf("evaluate vacancy %d: %w", idx+1, err)
			}
			if eval == nil {
				continue
			}

			job.Country = eval.Country
			job.Town = eval.Town
			job.WorkMode = eval.WorkMode
			job.IsTargetRole = eval.IsTargetRole
			job.IsEngineering = eval.IsEngineering
			job.IsEntryLevel = eval.IsEntryLevel
			job.IsEligible = eval.IsEligible
			job.FitReason = eval.FitReason
			job.EvaluatedAt = &eval.EvaluatedAt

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

	eval, err := EvaluateJob(ctx, e.st, job)
	if err != nil {
		return 0, fmt.Errorf("evaluate job: %w", err)
	}
	if eval == nil {
		_ = e.st.MarkAdProcessed(ctx, post.ID)
		return 0, nil
	}

	job.Country = eval.Country
	job.Town = eval.Town
	job.WorkMode = eval.WorkMode
	job.IsTargetRole = eval.IsTargetRole
	job.IsEngineering = eval.IsEngineering
	job.IsEntryLevel = eval.IsEntryLevel
	job.IsEligible = eval.IsEligible
	job.FitReason = eval.FitReason
	job.EvaluatedAt = &eval.EvaluatedAt

	if err := e.st.SaveJob(ctx, job); err != nil {
		return 0, fmt.Errorf("save job: %w", err)
	}

	_ = e.st.MarkAdProcessed(ctx, post.ID)
	if job.IsEligible {
		return 1, nil
	}
	return 0, nil
}

// ReprocessBetween re-evaluates all raw ads published between since and until.
func (e *TGEngine) ReprocessBetween(ctx context.Context, since, until time.Time) (int, error) {
	ads, err := e.st.GetRawAdsBetween(ctx, since, until, "telegram")
	if err != nil {
		return 0, fmt.Errorf("get raw ads between: %w", err)
	}
	if len(ads) == 0 {
		return 0, nil
	}

	if err := e.st.ResetRawAdsBetween(ctx, since, until, "telegram"); err != nil {
		return 0, fmt.Errorf("reset ads between: %w", err)
	}

	saved := 0
	for idx, ad := range ads {
		if ctx.Err() != nil {
			break
		}
		var post Post
		if err := json.Unmarshal([]byte(ad.Payload), &post); err != nil {
			slog.Warn("unmarshal raw ad payload failed", "ad_id", ad.ID, "error", err)
			continue
		}
		slog.Info("reprocessing post", "index", idx+1, "total", len(ads), "id", post.ID, "channel", post.Channel)
		n, err := e.processPost(ctx, post)
		if err != nil {
			slog.Warn("reprocess telegram post failed", "post_id", post.ID, "error", err)
			continue
		}
		saved += n
	}
	return saved, nil
}

// ReprocessPending processes all pending raw Telegram ads without resetting already processed ones.
func (e *TGEngine) ReprocessPending(ctx context.Context) (int, error) {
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
		slog.Info("processing pending post", "index", idx+1, "total", len(ads), "id", post.ID, "channel", post.Channel)
		n, err := e.processPost(ctx, post)
		if err != nil {
			slog.Warn("process pending post failed", "post_id", post.ID, "error", err)
			continue
		}
		saved += n
	}
	return saved, nil
}
