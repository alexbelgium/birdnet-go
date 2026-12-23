package notification

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nicholas-fedor/shoutrrr/pkg/format"
	"github.com/tphakala/birdnet-go/internal/errors"
	"github.com/tphakala/birdnet-go/internal/httpclient"
	"github.com/tphakala/birdnet-go/internal/privacy"
)

const (
	telegramAPIBase = "https://api.telegram.org"
	// telegramCaptionMaxChars is the sendPhoto caption limit, after entity parsing.
	telegramCaptionMaxChars = 1024
	telegramLinkLabel       = "View detection"
	// maxTelegramResponseBytes caps how much of a Telegram API response we read.
	// A successful sendPhoto response is a full Message object (photo-size array,
	// chat, caption_entities, …) that exceeds the 1 KB error-body cap; truncating
	// it would make the success JSON fail to parse and be misread as a failure.
	maxTelegramResponseBytes = 64 * 1024
)

// telegramResponse is the minimal Telegram Bot API response envelope.
type telegramResponse struct {
	OK          bool   `json:"ok"`
	Description string `json:"description"`
}

// parsedTelegramChat holds the resolved bot token and a single chat ID parsed
// from a Shoutrrr Telegram URL (telegram://<TOKEN>@telegram?chats=<CHAT_ID>).
type parsedTelegramChat struct {
	token    string
	chatID   string
	threadID string // forum topic, empty for none
	silent   bool   // notification=no: deliver without a sound
	apiBase  string // self-hosted Bot API server (apiurl), empty for Telegram's own
}

// parseTelegramShoutrrrURLs parses one or more Shoutrrr Telegram URLs and returns
// one parsedTelegramChat entry per (token, chatID) combination.
//
// Shoutrrr Telegram URL format: telegram://<BOT_TOKEN>@telegram?chats=<ID1>,<ID2>
// Multiple chat IDs may be comma-separated in the chats query parameter, or its
// alias channels. The options that apply to a photo (chat:topic, notification and
// apiurl) mean what they mean to Shoutrrr, whose keys ignore case.
// Returns nil if no URLs are valid Telegram URLs.
func parseTelegramShoutrrrURLs(urls []string) []parsedTelegramChat {
	var chats []parsedTelegramChat
	for _, raw := range urls {
		parsed, err := url.Parse(raw)
		if err != nil {
			continue
		}
		if !strings.EqualFold(parsed.Scheme, "telegram") {
			continue
		}
		username := parsed.User.Username()
		if username == "" {
			continue
		}
		token := username
		if pass, hasPass := parsed.User.Password(); hasPass {
			token += ":" + pass
		}
		options := make(map[string]string)
		for key, values := range parsed.Query() {
			options[strings.ToLower(key)] = values[0]
		}
		list := options["chats"]
		if list == "" {
			list = options["channels"]
		}
		notify, _ := format.ParseBool(options["notification"], true)
		for channel := range strings.SplitSeq(list, ",") {
			channel = strings.TrimSpace(channel)
			if channel == "" {
				continue
			}
			chat := parsedTelegramChat{
				token: token, chatID: channel, silent: !notify,
				apiBase: strings.TrimSuffix(options["apiurl"], "/"),
			}
			if id, thread, ok := strings.Cut(channel, ":"); ok {
				if _, err := strconv.Atoi(thread); err == nil {
					chat.chatID, chat.threadID = id, thread
				}
			}
			chats = append(chats, chat)
		}
	}
	return chats
}

// newTelegramHTTPClient creates an HTTP client suitable for Telegram API calls.
func newTelegramHTTPClient(timeout time.Duration) *httpclient.Client {
	cfg := httpclient.DefaultConfig()
	cfg.UserAgent = "BirdNET-Go-Telegram/1.0"
	if timeout > 0 {
		cfg.DefaultTimeout = timeout
	}
	return httpclient.New(&cfg)
}

// params returns the request parameters every message to the chat carries.
func (c *parsedTelegramChat) params() url.Values {
	params := url.Values{"chat_id": {c.chatID}, "parse_mode": {"HTML"}}
	if c.threadID != "" {
		params.Set("message_thread_id", c.threadID)
	}
	if c.silent {
		params.Set("disable_notification", "true")
	}
	return params
}

// sendTelegramPhoto sends a photo to a single Telegram chat using the sendPhoto API.
// photoURL must be a publicly reachable HTTPS URL — Telegram fetches it directly.
//
// When Telegram refuses the photo for good (it cannot fetch the image, or the chat
// does not allow photos), nothing was delivered, so the caption is sent as a text
// message instead. A failure that may be retried, or may hide a delivery such as a
// timeout, returns the photo error: a text then could arrive as a duplicate.
func sendTelegramPhoto(ctx context.Context, client *httpclient.Client, apiBase string, chat *parsedTelegramChat, photoURL, caption string) error {
	if chat.apiBase != "" {
		apiBase = chat.apiBase
	}
	photo := chat.params()
	photo.Set("photo", photoURL)
	photo.Set("caption", caption)
	photo.Set("show_caption_above_media", "true")
	err := callTelegramAPI(ctx, client, apiBase, chat.token, "sendPhoto", photo)

	refusal, refused := errors.AsType[*providerError](err)
	if !refused || refusal.Retryable || caption == "" {
		return err
	}
	text := chat.params()
	text.Set("text", caption)
	return callTelegramAPI(ctx, client, apiBase, chat.token, "sendMessage", text)
}

// callTelegramAPI performs a POST to the specified Telegram Bot API method.
// The bot token is kept out of any returned error messages via privacy.WrapError.
func callTelegramAPI(ctx context.Context, client *httpclient.Client, apiBase, token, method string, params url.Values) error {
	endpoint := fmt.Sprintf("%s/bot%s/%s", apiBase, token, method)
	body := strings.NewReader(params.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, body)
	if err != nil {
		return privacy.WrapError(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := client.Do(ctx, req)
	if err != nil {
		return privacy.WrapError(err)
	}
	defer func() { _ = resp.Body.Close() }()

	limitedBody, err := io.ReadAll(io.LimitReader(resp.Body, maxTelegramResponseBytes))
	if err != nil {
		return privacy.WrapError(err)
	}

	// Best-effort decode so error messages can surface Telegram's human-readable
	// description (e.g. "Bad Request: chat not found"). The description never
	// contains the bot token, so it is safe to include. A decode failure is only
	// fatal for a 200 response, which is checked below.
	var apiResp telegramResponse
	unmarshalErr := json.Unmarshal(limitedBody, &apiResp)
	detail := ""
	if apiResp.Description != "" {
		detail = ": " + apiResp.Description
	}

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= http.StatusInternalServerError {
		return &providerError{
			Err:       errors.Newf("telegram API returned HTTP %d%s", resp.StatusCode, detail).Component("notification").Category(errors.CategoryIntegration).Build(),
			Retryable: true,
		}
	}
	if resp.StatusCode != http.StatusOK {
		return &providerError{
			Err:       errors.Newf("telegram API returned HTTP %d%s", resp.StatusCode, detail).Component("notification").Category(errors.CategoryIntegration).Build(),
			Retryable: false,
		}
	}

	// HTTP 200: the body must be a well-formed Telegram envelope.
	if unmarshalErr != nil {
		return errors.New(unmarshalErr).Component("notification").Category(errors.CategoryIntegration).Build()
	}
	if !apiResp.OK {
		return &providerError{
			Err:       errors.Newf("telegram API error%s", detail).Component("notification").Category(errors.CategoryIntegration).Build(),
			Retryable: false,
		}
	}
	return nil
}

// extractPublicImageURL returns the bg_image_url from notification metadata if it is
// a publicly reachable HTTPS URL (not a local proxy). Returns empty string otherwise.
func extractPublicImageURL(n *Notification) string {
	raw, ok := n.Metadata["bg_image_url"]
	if !ok {
		return ""
	}
	imgURL, ok := raw.(string)
	if !ok || imgURL == "" {
		return ""
	}
	parsed, err := url.Parse(imgURL)
	if err != nil {
		return ""
	}
	// Validate the parsed scheme (not a raw string prefix): Telegram fetches this
	// URL server-side, so only real HTTPS URLs may pass.
	if !strings.EqualFold(parsed.Scheme, "https") {
		return ""
	}
	// Trim a trailing dot (FQDN root) so "localhost." / "127.0.0.1." cannot bypass
	// the loopback checks below.
	host := strings.TrimSuffix(parsed.Hostname(), ".")
	if host == "" || strings.EqualFold(host, "localhost") || strings.HasPrefix(host, "127.") {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
			return ""
		}
	}
	return imgURL
}

// buildTelegramCaption builds an HTML-formatted photo caption from the notification.
// imageURL, when non-empty, is stripped from the message text since the photo is
// being sent directly — showing the URL as text would be redundant.
// The limit applies to the visible text only: Telegram counts characters after
// entity parsing, so markup, escapes and the link target are free. Text is
// truncated before escaping so an HTML entity is never split. The link is always
// complete; the title, then the model line, then the body, get the remaining space.
func buildTelegramCaption(n *Notification, imageURL string) string {
	remaining := telegramCaptionMaxChars

	var link string
	if detURL, ok := n.Metadata["bg_detection_url"].(string); ok && detURL != "" {
		link = "\n<a href=\"" + htmlEscape(strings.ToValidUTF8(detURL, "")) + "\">" + telegramLinkLabel + "</a>"
		remaining -= 1 + utf8.RuneCountInString(telegramLinkLabel)
	}

	title := truncateTelegramText(n.Title, remaining)
	remaining -= utf8.RuneCountInString(title)
	caption := "<b>" + htmlEscape(title) + "</b>"
	if title == "" {
		caption = ""
	}

	// The model line is dropped whole when it does not fit beside the title and link.
	var modelLine string
	if modelName, ok := n.Metadata["bg_model_name"].(string); ok && modelName != "" {
		line := "\nModel: " + strings.ToValidUTF8(modelName, "")
		if size := utf8.RuneCountInString(line); size <= remaining {
			modelLine = htmlEscape(line)
			remaining -= size
		}
	}

	msg := strings.TrimSpace(n.Message)
	if imageURL != "" {
		msg = strings.TrimSpace(strings.ReplaceAll(msg, imageURL, ""))
	}
	// One character is reserved for the newline separating title and body.
	if body := truncateTelegramText(msg, remaining-1); body != "" {
		caption += "\n" + htmlEscape(body)
	}
	return strings.TrimPrefix(caption+modelLine+link, "\n")
}

// truncateTelegramText shortens s to at most limit characters, ending in an ellipsis
// when text was removed. Invalid UTF-8, which Telegram rejects, is replaced.
func truncateTelegramText(s string, limit int) string {
	runes := []rune(s)
	if len(runes) <= limit {
		return string(runes)
	}
	if limit <= 0 {
		return ""
	}
	return string(runes[:limit-1]) + "…"
}

// htmlEscape escapes the five HTML special characters required by Telegram HTML parse mode.
func htmlEscape(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	s = strings.ReplaceAll(s, "\"", "&quot;")
	return s
}
